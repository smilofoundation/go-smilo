package fasthotstuff

// The validators which change by votes (consensus/jvals): the backend side. The core sees them through Windows.

import (
	"errors"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

var errNoWindow = errors.New("fasthotstuff: the validators of the block are not known")

// extractVotes reads the fields of a header which the validator votes use, from the extra of this engine.
func extractVotes(h *types.Header) (*types.JolteonExtra, error) {
	e, err := types.CanonicalFastHotStuffExtra(h)
	if err != nil {
		return nil, err
	}
	return e.VotesView(), nil
}

// sets is the voting of the chain, nil on a chain whose validators are fixed.
func newSets(config *params.FastHotStuffConfig, chainID *big.Int) *jvals.Sets {
	if config.ValidatorVoteBlock == nil {
		return nil
	}
	genesis := jvals.List{Addrs: append([]common.Address{}, config.Validators...)}
	if len(config.BLSKeys) > 0 {
		for _, v := range config.Validators {
			genesis.Keys = append(genesis.Keys, append([]byte{}, config.BLSKeys[v].Key...))
		}
	}
	cfg := jvals.Config{Genesis: genesis, Block: config.ValidatorVoteBlock.Uint64(), Epoch: config.Epoch, Depth: 2, Extract: extractVotes}
	if genesis.Keys != nil {
		cfg.Check = func(validator common.Address, key, proof []byte) error {
			if chainID == nil {
				return errors.New("no chain id")
			}
			_, err := blscert.CheckKey(chainID, validator, key, proof)
			return err
		}
	}
	return jvals.New(cfg)
}

// dynWindows is the Windows of a backend, over the chain it runs on.
type dynWindows struct{ b *Backend }

// winCache keeps the certifiers of the windows by the id of their lists.
type winCache struct {
	wins  *lru.Cache // the id of the lists -> *Win
	of    *lru.Cache // block hash -> the window of the block
	after *lru.Cache // block hash -> the window of a child of the block
	desc  *lru.Cache // block hash -> the hash of the final block it descends from
}

func newWinCache() *winCache {
	w, _ := lru.New(64)
	o, _ := lru.New(512)
	a, _ := lru.New(512)
	d, _ := lru.New(512)
	return &winCache{wins: w, of: o, after: a, desc: d}
}

func windowID(lists []jvals.List) common.Hash {
	var data []interface{}
	for _, l := range lists {
		data = append(data, l.Addrs, l.Keys)
	}
	b, _ := rlp.EncodeToBytes(data)
	return types.RLPHash(b)
}

// window is the Win of the lists of a window.
func (b *Backend) window(genesis common.Hash, lists []jvals.List) (*Win, error) {
	id := windowID(lists)
	if v, ok := b.wins.wins.Get(id); ok {
		return v.(*Win), nil
	}
	plain := make([][]common.Address, len(lists))
	keys := map[common.Address][]byte{}
	for i, l := range lists {
		if len(l.Keys) != 0 && len(l.Keys) != len(l.Addrs) {
			return nil, fmt.Errorf("fasthotstuff: a list of validators with %d keys for %d", len(l.Keys), len(l.Addrs))
		}
		plain[i] = l.Addrs
		for j, k := range l.Keys {
			keys[l.Addrs[j]] = k
		}
	}
	var keyOf func(common.Address) []byte
	if lists[0].Keys != nil {
		keyOf = func(a common.Address) []byte { return keys[a] }
	}
	certs, err := jcert.NewWindow(plain, keyOf, genesis, "fasthotstuff", b.chainID, b.address, b.blsKey)
	if err != nil {
		return nil, fmt.Errorf("fasthotstuff: %w", err)
	}
	certs.UseHashes(jcert.FastHotStuffHashes)
	w := &Win{Certs: certs, Eff: lists[0].Addrs, ID: id, RepOn: b.repCfg != nil}
	b.wins.wins.Add(id, w)
	return w, nil
}

// stateOf is the validators after the block with this hash.
func (b *Backend) stateOf(hash common.Hash) (*jvals.State, error) {
	chain := b.chain
	if chain == nil {
		return nil, errNoWindow
	}
	if hash == chain.Genesis().Hash() {
		return b.sets.Genesis(), nil
	}
	h := chain.GetHeaderByHash(hash)
	if h == nil {
		return nil, errNoWindow
	}
	return b.sets.At(chain, h, nil)
}

// Of implements Windows.
func (w dynWindows) Of(hash common.Hash) (*Win, bool) {
	if v, ok := w.b.wins.of.Get(hash); ok {
		return v.(*Win), true
	}
	st, err := w.b.stateOf(hash)
	if err != nil {
		return nil, false
	}
	win, err := w.b.window(w.b.chain.Genesis().Hash(), st.Window())
	if err != nil {
		return nil, false
	}
	w.b.wins.of.Add(hash, win)
	return win, true
}

// After implements Windows.
func (w dynWindows) After(parent common.Hash) (*Win, bool) {
	if v, ok := w.b.wins.after.Get(parent); ok {
		return v.(*Win), true
	}
	st, err := w.b.stateOf(parent)
	if err != nil {
		return nil, false
	}
	child := w.b.sets.Preview(st, st.Rounds[0]+1)
	win, err := w.b.window(w.b.chain.Genesis().Hash(), child.Window())
	if err != nil {
		return nil, false
	}
	w.b.wins.after.Add(parent, win)
	return win, true
}

// Head implements Windows: the window of a child of the head of the chain, the validators this node talks to.
func (w dynWindows) Head() *Win {
	b := w.b
	head := b.chain.CurrentBlock()
	if head == nil {
		return w.fallback()
	}
	if win, ok := w.After(head.Hash()); ok {
		return win
	}
	return w.fallback()
}

// fallback is the window of the genesis.
func (w dynWindows) fallback() *Win {
	g := w.b.chain.Genesis().Hash()
	win, _ := w.After(g)
	return win
}

// Descends implements Windows: the block is the final block or one of its descendants.
func (w dynWindows) Descends(hash common.Hash) bool {
	chain := w.b.chain
	fin := chain.CurrentFinalBlock()
	if fin == nil {
		return true
	}
	// the walk back to the final block is long after a sync: what was found is kept, by the final block it was found for
	if v, ok := w.b.wins.desc.Get(hash); ok && v.(common.Hash) == fin.Hash() {
		return true
	}
	h := chain.GetHeaderByHash(hash)
	if h == nil {
		return false
	}
	n := fin.Number.Uint64()
	for h.Number.Uint64() > n {
		if h = chain.GetHeader(h.ParentHash, h.Number.Uint64()-1); h == nil {
			return false
		}
	}
	if h.Number.Uint64() == n && h.Hash() == fin.Hash() {
		w.b.wins.desc.Add(hash, fin.Hash())
		return true
	}
	return false
}

// dynChain is the host of a chain whose validators change: the node, and the windows of its blocks.
type dynChain struct {
	chainBackend
	dynWindows
}

// targets are the validators this node talks to: the lists in effect and pending after the head of the chain.
func (b *Backend) targets() []common.Address {
	if b.sets == nil || b.chain == nil {
		return b.config.Validators
	}
	return dynWindows{b}.Head().Certs.Union()
}

// memberAt tells whether this node is a validator of the chain at the head.
func (b *Backend) memberAt(head *types.Block) bool {
	if b.sets == nil || head == nil {
		return b.index >= 0
	}
	return b.memberOf(head.Hash())
}

// tryJoin starts the core of a node which became a validator: a list which has it is the head's.
func (b *Backend) tryJoin() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.core != nil || !b.started || b.host == nil || b.chain == nil {
		return
	}
	head := b.chain.CurrentBlock()
	if head == nil {
		return
	}
	blk := b.chain.GetBlock(head.Hash(), head.Number.Uint64())
	if blk == nil || !b.memberOf(blk.Hash()) {
		return
	}
	b.logger.Info("This node is a validator of the chain now: it takes part", "block", blk.NumberU64())
	if err := b.begin(blk, b.host); err != nil {
		b.logger.Error("The core could not be started", "err", err)
	}
}

// memberOf tells whether this node is in a list of the window of the children of the block.
func (b *Backend) memberOf(hash common.Hash) bool {
	st, err := b.stateOf(hash)
	if err != nil {
		return false
	}
	child := b.sets.Preview(st, st.Rounds[0]+1)
	return slices.Contains(jvals.Union(child.Window()), b.address)
}

// verifyVotes is what verifyHeader does of the validators of a chain with votes: the fields of the header, the QC of the parent
// against the window of the parent, the TC against the window of the block, and the leader of the round among the validators in
// effect. It returns the extra data it decoded.
func (b *Backend) verifyVotes(chain consensus.ChainReader, header, parent *types.Header, parents []*types.Header, genesis common.Hash, extra *types.FastHotStuffExtra, pr uint64) error {
	var before []*types.Header
	if len(parents) > 0 {
		before = parents[:len(parents)-1]
	}
	number := header.Number.Uint64()
	var pst *jvals.State
	var err error
	if number == 1 {
		pst = b.sets.Genesis()
	} else if pst, err = b.sets.At(chain, parent, before); err != nil {
		return err
	}
	if err := b.sets.Verify(header, extra.VotesView(), pst); err != nil {
		return err
	}
	qc := extra.QC
	if number > 1 {
		pw, err := b.window(genesis, pst.Window())
		if err != nil {
			return err
		}
		if err := verifyQC(pw.Certs, qc); err != nil {
			return err
		}
	}
	child := b.sets.Preview(pst, extra.Round)
	cw, err := b.window(genesis, child.Window())
	if err != nil {
		return err
	}
	if extra.TC != nil {
		// the same windows as the core: the timeouts are checked against the window after the block of the TC's highest QC, and that QC
		// against the window of its own block. A node which does not have that block cannot decide: it is an unknown ancestor, and the
		// proposal comes again (documented limit).
		hq := extra.TC.HighQC
		if hq == nil {
			return types.ErrInvalidFastHotStuffTC
		}
		if extra.TC.MaxHighQCRound() == 0 && !hq.IsGenesis(genesis) {
			return types.ErrInvalidFastHotStuffTC // no block to look for: a made up hash
		}
		// the block of the QC is in the chain or among the headers of the batch which is checked before this one
		of, after, err := b.windowsOfHash(chain, genesis, hq.Hash, parents)
		if err != nil {
			return err
		}
		if err := verifyTCOnly(after.Certs, extra.TC); err != nil {
			return err
		}
		if extra.TC.MaxHighQCRound() > 0 {
			if err := verifyQC(of.Certs, hq); err != nil {
				return err
			}
		}
	}
	leader := cw.Leader(extra.Round)
	if b.repCfg != nil {
		var ok bool
		if leader, ok = b.repLeader(chain, parent, cw.ID, cw.Eff, extra.Round, parents); !ok {
			return consensus.ErrUnknownAncestor
		}
	}
	if header.Coinbase != leader {
		return errInvalidLeader
	}
	return nil
}

// windowsOfHash are the window of the block with this hash (the one which certifies it) and the one after it (for its children). The block
// is one of the headers before the one which is checked (a batch of headers which are not in the chain yet) or is in the chain; a block
// which is neither is an unknown ancestor: it is no verdict on the header, the header is taken again when the block is there.
func (b *Backend) windowsOfHash(chain consensus.ChainReader, genesis, hash common.Hash, batch []*types.Header) (of, after *Win, err error) {
	var st *jvals.State
	switch {
	case hash == genesis:
		st = b.sets.Genesis()
	default:
		var h *types.Header
		var before []*types.Header
		for i, x := range batch {
			if x.Hash() == hash {
				h, before = x, batch[:i]
			}
		}
		if h == nil {
			if h = chain.GetHeaderByHash(hash); h == nil {
				return nil, nil, consensus.ErrUnknownAncestor
			}
		}
		if st, err = b.sets.At(chain, h, before); err != nil {
			return nil, nil, err
		}
	}
	if of, err = b.window(genesis, st.Window()); err != nil {
		return nil, nil, err
	}
	if after, err = b.window(genesis, b.sets.Preview(st, st.Rounds[0]+1).Window()); err != nil {
		return nil, nil, err
	}
	return of, after, nil
}

// votesOf is the vote and the checkpoint which the header of a block after the parent carries.
func (b *Backend) votesOf(parent common.Hash, round uint64) (*types.ValidatorVote, []byte, []byte, *types.JolteonCheckpoint) {
	if b.sets == nil {
		return nil, nil, nil, nil
	}
	st, err := b.stateOf(parent)
	if err != nil {
		return nil, nil, nil, nil
	}
	return b.sets.Prepare(st, round, b.address)
}

// listsAfter are the list in effect for the children of the block and, when the last checkpoint is not committed yet, the one which is
// pending.
func (b *Backend) listsAfter(hash common.Hash) (eff, pending []common.Address) {
	st, err := b.stateOf(hash)
	if err != nil {
		return b.config.Validators, nil
	}
	child := b.sets.Preview(st, st.Rounds[0]+1)
	w := child.Window()
	eff = w[0].Addrs
	if len(w) > 1 {
		pending = w[1].Addrs
	}
	return eff, pending
}

// parentOf is the hash of the block before the one with this number: the one whose children the validators in effect are for
// (latest: the head, for the next block).
func (b *Backend) parentOf(number *rpc.BlockNumber) (common.Hash, error) {
	b.mu.RLock()
	bc := b.chain
	b.mu.RUnlock()
	if bc == nil {
		return common.Hash{}, errUnknownBlock
	}
	if number == nil || *number == rpc.LatestBlockNumber {
		return bc.CurrentBlock().Hash(), nil
	}
	if *number <= 0 {
		return bc.Genesis().Hash(), nil
	}
	h := bc.GetHeaderByNumber(uint64(*number) - 1)
	if h == nil {
		return common.Hash{}, errUnknownBlock
	}
	return h.Hash(), nil
}
