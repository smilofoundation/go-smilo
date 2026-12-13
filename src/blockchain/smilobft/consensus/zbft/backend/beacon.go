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
)

// revealPool keeps the reveals which were checked, by epoch and index.
type revealPool struct {
	mu    sync.Mutex
	items map[uint64]map[uint64][]byte
}

func newRevealPool() *revealPool { return &revealPool{items: map[uint64]map[uint64][]byte{}} }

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
			}
		}
	}
	if _, ok := m[index]; ok {
		return false
	}
	m[index] = append([]byte(nil), sig...)
	return true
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
	// what costs nothing before what opens the state: a reveal we have, or of no member
	if sb.reveals.get(r.Epoch, r.Index) != nil {
		return nil
	}
	committee, err := sb.blockchain.CommitteeByHeight(next)
	if err != nil {
		return nil
	}
	if r.Index >= uint64(committee.Len()) {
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
		return err
	}
	sb.relayKnown.Add(hash, true)
	sb.reveals.add(r.Epoch, r.Index, r.Sig)
	sb.sendReveal(raw, hash, sender)
	return nil
}

// revealSend names a send of a reveal to a peer which is not done.
type revealSend struct {
	peer string
	hash common.Hash
}

// sendReveal sends a reveal to the engine peers which have not got it (but the one it came from).
func (sb *Backend) sendReveal(raw []byte, hash common.Hash, from common.Address) {
	lister, ok := sb.Broadcaster.(router.PeerLister)
	if !ok {
		return
	}
	var origin consensus.Peer
	if from != (common.Address{}) {
		origin, _ = sb.Broadcaster.FindPeer(from)
	}
	for _, p := range lister.AllPeers() {
		if p == origin || p.Cache().Contains(hash) {
			continue
		}
		// one send at a time to a peer for a reveal: the loop comes round every second, a slow peer must not collect goroutines
		key := revealSend{peer: p.String(), hash: hash}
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
			p.Cache().Add(hash, true)
		}(p)
	}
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
	return &types.Reveal{Index: idx, Sig: append([]byte(nil), sig...)}
}
