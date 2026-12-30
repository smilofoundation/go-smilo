package monadbft

// The validators which change by votes (consensus/jvals): the backend side. The core sees them through Windows, the types through
// types.MonadWindows.

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

var errNoWindow = errors.New("monadbft: the validators of the block are not known")

// extractVotes reads the fields of a header which the validator votes use, from the extra of this engine: the round it gives is the view
// of the QC the header carries (types.MonadExtra.VotesView).
func extractVotes(h *types.Header) (*types.JolteonExtra, error) {
	e, err := types.CanonicalMonadExtra(h)
	if err != nil {
		return nil, err
	}
	return e.VotesView(), nil
}

// newSets is the voting of the chain, nil on a chain whose validators are fixed.
func newSets(config *params.MonadBFTConfig, chainID *big.Int) *jvals.Sets {
	if config.ValidatorVoteBlock == nil {
		return nil
	}
	genesis := jvals.List{Addrs: append([]common.Address{}, config.Validators...)}
	if len(config.BLSKeys) > 0 {
		for _, v := range config.Validators {
			genesis.Keys = append(genesis.Keys, append([]byte{}, config.BLSKeys[v].Key...))
		}
	}
	// OwnRound: the extract gives the view of the QC a header carries, and a block is committed by two QCs of views in a row
	cfg := jvals.Config{Genesis: genesis, Block: config.ValidatorVoteBlock.Uint64(), Epoch: config.Epoch, Depth: 2, OwnRound: true, Extract: extractVotes}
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

// winCache keeps the windows by the id of their lists, and by the block they were found for. The window of a block is a function of the
// headers up to it, which do not change, so nothing here is ever stale; what was not found (an unknown block) is not kept.
type winCache struct {
	wins  *lru.Cache // the id of the lists -> *Win
	of    *lru.Cache // block hash -> the window of the block
	after *lru.Cache // afterKey -> the window of a child of the block
	desc  *lru.Cache // block hash -> the hash of the final block it descends from
}

// afterKey is what the window of the children of a block depends on: the block, and whether the QC they carry commits its parent (the
// only thing jvals reads of the view of the QC).
type afterKey struct {
	hash   common.Hash
	commit bool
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
			return nil, fmt.Errorf("monadbft: a list of validators with %d keys for %d", len(l.Keys), len(l.Addrs))
		}
		plain[i] = l.Addrs
		for j, k := range l.Keys {
			keys[l.Addrs[j]] = k
		}
	}
	chain := types.MonadChain{Validators: plain[0], Genesis: genesis}
	if len(plain) > 1 {
		chain.Lists = plain
	}
	w := &Win{Chain: chain, ID: id, RepOn: b.repCfg != nil}
	if lists[0].Keys != nil {
		certs, err := monadcert.NewWindow(plain, func(a common.Address) []byte { return keys[a] }, genesis, b.chainID, b.address, b.blsKey)
		if err != nil {
			return nil, fmt.Errorf("monadbft: %w", err)
		}
		// the windows of a node are one count of pairings
		b.cmu.Lock()
		if b.counter == nil {
			b.counter = certs
		} else {
			certs.ShareCount(b.counter)
		}
		b.cmu.Unlock()
		w.Certs, w.Chain.Certs = certs, certs
	}
	b.wins.wins.Add(id, w)
	return w, nil
}

// Pairings is how many signatures this node has checked in all the windows it has used (the certifier counts them: see monadcert).
func (b *Backend) Pairings() uint64 {
	b.cmu.Lock()
	defer b.cmu.Unlock()
	if b.counter != nil {
		return b.counter.Pairings()
	}
	if b.certs != nil {
		return b.certs.Pairings()
	}
	return 0
}

// reader is what the windows read of the chain: headers by hash, and by hash and number for the fold of the votes.
type reader interface {
	jvals.Reader
	GetHeaderByHash(hash common.Hash) *types.Header
}

// resolver finds the windows around a block: in the chain, or among the headers of a batch which is checked before it is in the chain.
type resolver struct {
	b       *Backend
	chain   reader
	genesis common.Hash
	batch   []*types.Header // the headers before the one which is checked, in a batch of a sync (in order, each the parent of the next)
	tip     common.Hash     // the parent hash of the header which is checked: the hash of the last of the batch
}

// stateOf is the validators after the block with this hash. A block which is neither in the batch nor in the chain is unknown.
func (r resolver) stateOf(hash common.Hash) (*jvals.State, error) {
	if hash == r.genesis {
		return r.b.sets.Genesis(), nil
	}
	var h *types.Header
	var before []*types.Header
	// the hash of a header of the batch is the parent hash of the next one (the last: of the header which is checked): no header is hashed
	// again for each lookup, which a batch of thousands of headers would pay as many times as it has headers. A batch which is not a chain
	// is refused by the check of the parent hash of its header, before anything of it counts.
	for i := len(r.batch) - 1; i >= 0; i-- {
		next := r.tip
		if i+1 < len(r.batch) {
			next = r.batch[i+1].ParentHash
		}
		if next == hash {
			h, before = r.batch[i], r.batch[:i]
			break
		}
	}
	if h == nil {
		if h = r.chain.GetHeaderByHash(hash); h == nil {
			return nil, errNoWindow
		}
	}
	return r.b.sets.At(r.chain, h, before)
}

// of is the window of the block: its own lists (the ones whose quorums certify it).
func (r resolver) of(hash common.Hash) (*Win, bool) {
	if len(r.batch) == 0 {
		if v, ok := r.b.wins.of.Get(hash); ok {
			return v.(*Win), true
		}
	}
	st, err := r.stateOf(hash)
	if err != nil {
		return nil, false
	}
	win, err := r.b.window(r.genesis, st.Window())
	if err != nil {
		return nil, false
	}
	r.b.wins.of.Add(hash, win)
	return win, true
}

// after is the window of a child of the block which carries a QC of this view for it.
func (r resolver) after(hash common.Hash, qcView uint64) (*Win, bool) {
	st, err := r.stateOf(hash)
	if err != nil {
		return nil, false
	}
	key := afterKey{hash, qcView == st.Rounds[0]+1}
	if v, ok := r.b.wins.after.Get(key); ok {
		return v.(*Win), true
	}
	win, err := r.b.window(r.genesis, r.b.sets.Preview(st, qcView).Window())
	if err != nil {
		return nil, false
	}
	r.b.wins.after.Add(key, win)
	return win, true
}

// chainWindows is the resolver as types.MonadWindows.
type chainWindows struct{ r resolver }

func (c chainWindows) Of(hash common.Hash) (types.MonadChain, bool) {
	w, ok := c.r.of(hash)
	if !ok {
		return types.MonadChain{}, false
	}
	return w.Chain, true
}

func (c chainWindows) After(hash common.Hash, qcView uint64) (types.MonadChain, bool) {
	w, ok := c.r.after(hash, qcView)
	if !ok {
		return types.MonadChain{}, false
	}
	return w.Chain, true
}

// dynWindows is the Windows of a backend, over the chain it runs on.
type dynWindows struct{ b *Backend }

func (w dynWindows) resolver() (resolver, bool) {
	chain := w.b.chain
	if chain == nil {
		return resolver{}, false
	}
	return resolver{b: w.b, chain: chain, genesis: chain.Genesis().Hash()}, true
}

// Of implements Windows.
func (w dynWindows) Of(hash common.Hash) (*Win, bool) {
	r, ok := w.resolver()
	if !ok {
		return nil, false
	}
	return r.of(hash)
}

// After implements Windows.
func (w dynWindows) After(hash common.Hash, qcView uint64) (*Win, bool) {
	r, ok := w.resolver()
	if !ok {
		return nil, false
	}
	return r.after(hash, qcView)
}

// noCommit is a QC view which commits nothing: no QC view is one above the one of its parent's block and one below it at once.
func noCommit(st *jvals.State) uint64 { return st.Rounds[0] + 2 }

// afterAny is the window of the children of the block whatever QC they carry: the lists in effect and pending which no commit has taken
// away yet, a superset of what any child has.
func (w dynWindows) afterAny(hash common.Hash) (*Win, bool) {
	r, ok := w.resolver()
	if !ok {
		return nil, false
	}
	st, err := r.stateOf(hash)
	if err != nil {
		return nil, false
	}
	return r.after(hash, noCommit(st))
}

// Head implements Windows: the window of a child of the head of the chain, the validators this node talks to.
func (w dynWindows) Head() *Win {
	b := w.b
	if head := b.chain.CurrentBlock(); head != nil {
		if win, ok := w.afterAny(head.Hash()); ok {
			return win
		}
	}
	return w.fallback()
}

// fallback is the window of the genesis.
func (w dynWindows) fallback() *Win {
	win, _ := w.afterAny(w.b.chain.Genesis().Hash())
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
	return dynWindows{b}.Head().Union()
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

// memberOf tells whether this node is in a list of the window of the children of the block, whatever QC they carry.
func (b *Backend) memberOf(hash common.Hash) bool {
	w, ok := dynWindows{b}.afterAny(hash)
	return ok && w.Has(b.address)
}

// verifyVotes is what verifyHeader does of the validators of a chain with votes: the fields of the header against the state of its
// parent, and the leader of the view among the validators in effect after the parent, in the view of the QC the header carries. The QC of
// the header (against the window of the parent) and the rest are checked by the chain which the caller made with windows.
func (b *Backend) verifyVotes(chain consensus.ChainReader, header, parent *types.Header, parents []*types.Header, genesis common.Hash, extra *types.MonadExtra) error {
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
	cw, err := b.window(genesis, b.sets.Preview(pst, extra.QC.View).Window())
	if err != nil {
		return err
	}
	leader := cw.Leader(extra.BlockView)
	if b.repCfg != nil {
		var ok bool
		if leader, ok = b.repLeader(chain, parent, cw.ID, cw.Eff(), extra.BlockView, parents); !ok {
			return consensus.ErrUnknownAncestor
		}
	}
	if header.Coinbase != leader {
		return errInvalidLeader
	}
	return nil
}

// votesOf is the vote and the checkpoint which the header of a block after the parent carries, with the view of the QC it carries.
func (b *Backend) votesOf(parent common.Hash, qcView uint64) (*types.ValidatorVote, []byte, []byte, *types.JolteonCheckpoint) {
	if b.sets == nil {
		return nil, nil, nil, nil
	}
	r, ok := dynWindows{b}.resolver()
	if !ok {
		return nil, nil, nil, nil
	}
	st, err := r.stateOf(parent)
	if err != nil {
		return nil, nil, nil, nil
	}
	return b.sets.Prepare(st, qcView, b.address)
}

// listsAfter are the list in effect for the children of the block and, when the last checkpoint is not committed yet, the one which is
// pending.
func (b *Backend) listsAfter(hash common.Hash) (eff, pending []common.Address) {
	w, ok := dynWindows{b}.afterAny(hash)
	if !ok {
		return b.config.Validators, nil
	}
	eff = w.Eff()
	if lists := w.Chain.Lists; len(lists) > 1 {
		pending = lists[1]
	}
	return eff, pending
}

// stateOf is the validators after the block with this hash.
func (b *Backend) stateOf(hash common.Hash) (*jvals.State, error) {
	r, ok := dynWindows{b}.resolver()
	if !ok {
		return nil, errNoWindow
	}
	return r.stateOf(hash)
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
