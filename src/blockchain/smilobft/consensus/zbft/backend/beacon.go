package backend

import (
	"bytes"
	"io"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/router"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
)

// The reveals of the beacon (consensus/zbft/staking/beacon.go) travel as messages of their own on the engine channel (code 0x16): a member
// signs the message of its epoch in its window and sends it to the peers; every node which checks it keeps it and sends it on, and the
// proposer of a block of the window puts it in the header.

// revealMsg is the message on the wire.
type revealMsg struct {
	Epoch uint64
	Index uint64
	Sig   []byte
}

const (
	revealLoopInterval = time.Second
	maxRevealEpochs    = 4
	maxRevealMsg       = 512
	// revealResend is how long a node waits before it sends a reveal which is not on the chain yet to the same peer again: a peer which is
	// behind (not in the epoch of the reveal yet) drops it without a word, and a send which worked says nothing of what the peer did with it
	revealResend = 10 * time.Second
	// revealSentKeep is how long the record of a send is kept (a reveal is on the chain long before)
	revealSentKeep = time.Minute
)

// revealPool keeps the reveals which were checked, by epoch and index.
type revealPool struct {
	mu    sync.Mutex
	items map[uint64]map[uint64][]byte
	// committee is the fingerprint of the committee the reveals of an epoch were checked against
	committee map[uint64]common.Hash
}

func newRevealPool() *revealPool {
	return &revealPool{items: map[uint64]map[uint64][]byte{}, committee: map[uint64]common.Hash{}}
}

// align makes the pool of an epoch the one of the committee given: the reveals are by index, so when the committee of the epoch is not the
// one they were checked against (a recovery fork replaced it) they are for other members and are dropped (a reveal which is not the
// member's would make every block of its window invalid).
func (p *revealPool) align(epoch uint64, c *types.Committee) {
	var buf bytes.Buffer
	for i := range c.Members {
		buf.Write(c.Members[i].Address.Bytes())
		buf.Write(c.Members[i].ConsensusKeyBytes)
	}
	fp := crypto.Keccak256Hash(buf.Bytes())
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.committee[epoch]; ok && old != fp {
		delete(p.items, epoch)
	}
	p.committee[epoch] = fp
	for e := range p.committee {
		if epoch > maxRevealEpochs && e < epoch-maxRevealEpochs {
			delete(p.committee, e)
		}
	}
}

// remove drops the reveal of a member (one which does not verify against the committee the node has now).
func (p *revealPool) remove(epoch, index uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.items[epoch], index)
}

func (p *revealPool) add(epoch, index uint64, sig []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.items[epoch]
	if m == nil {
		m = map[uint64][]byte{}
		p.items[epoch] = m
		// keep the latest epochs only
		for e := range p.items {
			if epoch > maxRevealEpochs && e < epoch-maxRevealEpochs {
				delete(p.items, e)
				delete(p.committee, e)
			}
		}
	}
	if _, ok := m[index]; ok {
		return false
	}
	m[index] = append([]byte(nil), sig...)
	return true
}

// has says whether the pool has a reveal of the epoch.
func (p *revealPool) has(epoch uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.items[epoch]) > 0
}

// epochItems are the reveals of an epoch which the pool has, by index (copies).
func (p *revealPool) epochItems(epoch uint64) map[uint64][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[uint64][]byte, len(p.items[epoch]))
	for i, sig := range p.items[epoch] {
		out[i] = append([]byte(nil), sig...)
	}
	return out
}

func (p *revealPool) get(epoch, index uint64) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.items[epoch][index]
}

// beaconMembers are the members of a committee in the order of the index, with their seal address and BLS key.
func beaconMembers(c *types.Committee) []staking.BeaconMember {
	out := make([]staking.BeaconMember, len(c.Members))
	for i := range c.Members {
		out[i] = staking.BeaconMember{Seal: c.Members[i].Address, BLS: c.Members[i].ConsensusKeyBytes}
	}
	return out
}

// handleReveal checks a reveal of a peer, keeps it and sends it on. A reveal which is not valid is the fault of the peer.
func (sb *Backend) handleReveal(sender common.Address, p2pMsg p2p.Msg) error {
	reader, ok := p2pMsg.Payload.(*bytes.Reader)
	if !ok {
		return errDecodeFailed
	}
	// a reveal is about 150 bytes: never read more than a little above the limit, whatever the peer sends
	raw, err := io.ReadAll(io.LimitReader(reader, maxRevealMsg+1))
	if err != nil || len(raw) > maxRevealMsg {
		return errDecodeFailed
	}
	var r revealMsg
	if err := rlp.DecodeBytes(raw, &r); err != nil {
		return errDecodeFailed
	}
	hash := crypto.Keccak256Hash(raw)
	if !sb.coreRunning.Load() || sb.relayKnown.Contains(hash) || sb.blockchain == nil {
		return nil
	}
	if !sb.relayBudget.allow(sender, time.Now()) {
		return nil
	}
	sp := sb.stakingParams()
	head := sb.blockchain.CurrentBlock()
	next := head.Number.Uint64() + 1
	if r.Epoch != sp.EpochOf(next) {
		return nil // an epoch which is over, or not begun: the chain does not need it
	}
	committee, err := sb.blockchain.CommitteeByHeight(next)
	if err != nil {
		return nil
	}
	sb.reveals.align(r.Epoch, committee)
	// what costs nothing before what opens the state: a reveal we have, or of no member
	if sb.reveals.get(r.Epoch, r.Index) != nil {
		return nil
	}
	// near a recovery fork the committee of this node may be the old one or the new one: a reveal which does not fit is dropped, it is
	// not the fault of the peer (the peer would be cut off by every node which is a block behind, again and again)
	near := sb.nearRecovery(next, 2*sp.EpochPeriod)
	if r.Index >= uint64(committee.Len()) {
		if near {
			return nil
		}
		return staking.ErrRevealIndex
	}
	db, _, err := sb.blockchain.StateAt(head.Root)
	if err != nil {
		return nil
	}
	if _, done := staking.RevealOf(db, r.Epoch, r.Index); done {
		return nil // it is on the chain; nothing is kept of it, so a peer cannot fill the cache of the relay with them
	}
	if err := staking.CheckRevealSig(db, sp, r.Epoch, r.Index, r.Sig, beaconMembers(committee)); err != nil {
		if near {
			return nil
		}
		return err
	}
	sb.relayKnown.Add(hash, true)
	sb.reveals.add(r.Epoch, r.Index, r.Sig)
	sb.sendReveal(raw, hash, sender)
	return nil
}

// revealSend names a send of a reveal to a peer.
type revealSend struct {
	peer string
	hash common.Hash
}

// sendReveal sends a reveal to the engine peers (but the one it came from) which were not sent it in the last revealResend: a send which
// worked does not mean the peer kept it (one which is behind drops a reveal of an epoch it has not reached), so the reveals which are not
// on the chain are sent again by the loop until they are.
func (sb *Backend) sendReveal(raw []byte, hash common.Hash, from common.Address) {
	lister, ok := sb.Broadcaster.(router.PeerLister)
	if !ok {
		return
	}
	var origin consensus.Peer
	if from != (common.Address{}) {
		origin, _ = sb.Broadcaster.FindPeer(from)
	}
	now := time.Now()
	for _, p := range lister.AllPeers() {
		if p == origin {
			continue
		}
		key := revealSend{peer: p.String(), hash: hash}
		if at, ok := sb.revealSentAt.Load(key); ok && now.Sub(at.(time.Time)) < revealResend {
			continue
		}
		// one send at a time to a peer for a reveal: the loop comes round every second, a slow peer must not collect goroutines
		if _, busy := sb.revealSending.LoadOrStore(key, struct{}{}); busy {
			continue
		}
		go func(p consensus.Peer) {
			defer sb.revealSending.Delete(key)
			if err := p.SendRaw(message.RevealNetworkMsg, raw); err != nil {
				// the peer is not marked: the next round of the loop sends it again
				sb.logger.Debug("Beacon: failed to send a reveal", "peer", p.String(), "err", err)
				return
			}
			sb.revealSentAt.Store(key, time.Now())
		}(p)
	}
}

// regossipReveals sends again the reveals of the epoch which the node has and the chain has not, and forgets the old records of sends.
// A node which was behind when a reveal went by has dropped it; this is how it gets it when it is in the epoch.
func (sb *Backend) regossipReveals(epoch uint64, db *state.StateDB, committee *types.Committee) {
	sp := sb.stakingParams()
	members := beaconMembers(committee)
	for idx, sig := range sb.reveals.epochItems(epoch) {
		if _, done := staking.RevealOf(db, epoch, idx); done {
			continue
		}
		// what is not the reveal of the member of the committee of the head (a pool from before a recovery fork, or a race with it) is
		// not sent: a peer would take it for a fault
		if err := staking.CheckRevealSig(db, sp, epoch, idx, sig, members); err != nil {
			sb.reveals.remove(epoch, idx)
			continue
		}
		raw, err := rlp.EncodeToBytes(&revealMsg{Epoch: epoch, Index: idx, Sig: sig})
		if err != nil {
			continue
		}
		sb.sendReveal(raw, crypto.Keccak256Hash(raw), common.Address{})
	}
	now := time.Now()
	sb.revealSentAt.Range(func(k, v interface{}) bool {
		if now.Sub(v.(time.Time)) > revealSentKeep {
			sb.revealSentAt.Delete(k)
		}
		return true
	})
}

// beaconLoop makes the reveal of the node when its window opens, and sends it until it is on the chain.
func (sb *Backend) beaconLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(revealLoopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			sb.tickBeacon()
		}
	}
}

func (sb *Backend) tickBeacon() {
	// coreRunning is set by Start after the chain and the broadcaster were: read it first, the loop begins when the config is set
	if !sb.coreRunning.Load() || sb.blockchain == nil || sb.Broadcaster == nil {
		return
	}
	sp := sb.stakingParams()
	head := sb.blockchain.CurrentBlock()
	next := head.Number.Uint64() + 1
	committee, err := sb.blockchain.CommitteeByHeight(next)
	if err != nil {
		return
	}
	// the address and the key of the node are of one term: read together
	sb.keyMu.RLock()
	self, key := sb.address, sb.consensusKey
	sb.keyMu.RUnlock()
	idx := -1
	for i := range committee.Members {
		if committee.Members[i].Address == self {
			idx = i
			break
		}
	}
	epoch := sp.EpochOf(next)
	sb.reveals.align(epoch, committee)
	// the reveals the node has which are not on the chain are sent again (to the peers which were not sent them lately)
	if sb.reveals.has(epoch) {
		if db, _, err := sb.blockchain.StateAt(head.Root); err == nil {
			sb.regossipReveals(epoch, db, committee)
		}
	}
	// the reveal is sent from two blocks before the window of the member opens, so the proposer of its first block has it
	due := false
	for h := next; h <= next+2 && sp.EpochOf(h) == epoch; h++ {
		if w, ok := staking.RevealWindow(sp.EpochPeriod, h, committee.Len()); ok && w == uint64(idx) {
			due = true
		}
	}
	if idx < 0 || !due {
		return
	}
	db, _, err := sb.blockchain.StateAt(head.Root)
	if err != nil {
		return
	}
	if _, done := staking.RevealOf(db, epoch, uint64(idx)); done {
		return // it is on the chain
	}
	sig := sb.reveals.get(epoch, uint64(idx))
	if sig != nil && staking.CheckRevealSig(db, sp, epoch, uint64(idx), sig, beaconMembers(committee)) != nil {
		sb.reveals.remove(epoch, uint64(idx)) // not the reveal of this member: a recovery fork changed the committee
		sig = nil
	}
	if sig == nil {
		seed, ok := staking.SeedOf(db, epoch)
		if !ok {
			return
		}
		in := staking.RevealInput(sp.ChainID, epoch, seed)
		sig = key.Sign(in[:]).Marshal()
		// a signature which does not verify (the BLS key of the node is not the one of its member) would stay in the pool for the
		// epoch and make every block this node proposes in its window invalid: it is not kept
		if err := staking.CheckRevealSig(db, sp, epoch, uint64(idx), sig, beaconMembers(committee)); err != nil {
			sb.logger.Error("Beacon: the reveal of the node does not verify, the key of the node is not the one of its member", "err", err)
			return
		}
		sb.reveals.add(epoch, uint64(idx), sig)
		sb.logger.Info("Beacon: the reveal of the member is made", "epoch", epoch, "index", idx)
	}
	raw, err := rlp.EncodeToBytes(&revealMsg{Epoch: epoch, Index: uint64(idx), Sig: sig})
	if err != nil {
		return
	}
	sb.sendReveal(raw, crypto.Keccak256Hash(raw), common.Address{})
}

// pendingReveal is the reveal a proposer puts in the block at `height`: the one of the member of the window, if the node has it and the
// chain has not.
func (sb *Backend) pendingReveal(parent *types.Header, height uint64, committee *types.Committee) *types.Reveal {
	if !sb.zbft.Terms() || sb.reveals == nil {
		return nil
	}
	sp := sb.stakingParams()
	epoch := sp.EpochOf(height)
	idx, ok := staking.RevealWindow(sp.EpochPeriod, height, committee.Len())
	if !ok {
		return nil
	}
	sb.reveals.align(epoch, committee)
	sig := sb.reveals.get(epoch, idx)
	if sig == nil {
		return nil
	}
	db, _, err := sb.blockchain.StateAt(parent.Root)
	if err != nil {
		return nil
	}
	if _, done := staking.RevealOf(db, epoch, idx); done {
		return nil
	}
	// a reveal which is not the member's (the committee was replaced by a recovery fork after it was checked) would make the block invalid
	if err := staking.CheckRevealSig(db, sp, epoch, idx, sig, beaconMembers(committee)); err != nil {
		sb.reveals.remove(epoch, idx)
		return nil
	}
	return &types.Reveal{Index: idx, Sig: append([]byte(nil), sig...)}
}

// nearRecovery says whether a recovery fork of the config is within `span` blocks of the height.
func (sb *Backend) nearRecovery(height, span uint64) bool {
	for _, f := range sb.zbft.RecoveryForks {
		if f.Block+span >= height && height+span >= f.Block {
			return true
		}
	}
	return false
}
