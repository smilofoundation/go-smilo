package chainedhotstuff

// The validators which change by votes (consensus/jvals): the backend side. The core sees them through Windows.

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// Win is the validators which certify a block: the window of the lists (a certificate needs a quorum in each), the list in effect
// (the leaders of the rounds come from it), and the certifier of the window.
type Win struct {
	Certs *jcert.Certifier
	Eff   []common.Address
	ID    common.Hash // of the lists and their keys: what a cache of verified certificates is keyed by
}

// Leader is the leader of the round among the validators in effect.
func (w *Win) Leader(round uint64) common.Address { return types.ChainedHotStuffLeader(w.Eff, round) }

// Windows is what the core needs of a chain whose validators change. A host which does not have it has the validators of the genesis.
type Windows interface {
	// Of is the window of the block with this hash (the one whose quorums certify it), false if the block is not known.
	Of(hash common.Hash) (*Win, bool)
	// After is the window of a block which extends the block with this hash, false if the parent is not known.
	After(parent common.Hash) (*Win, bool)
	// Reach are the validators which this node talks to: the lists in effect and pending at its head. A message of one of them
	// is read; the others are not.
	Reach() (list []common.Address, set map[common.Address]struct{})
}

var errNoWindow = errors.New("chained hotstuff: the validators of the block are not known")

// sets is the voting of the chain, nil on a chain whose validators are fixed.
func newSets(config *params.ChainedHotStuffConfig, chainID *big.Int) *jvals.Sets {
	if config.ValidatorVoteBlock == nil {
		return nil
	}
	genesis := jvals.List{Addrs: append([]common.Address{}, config.Validators...)}
	if len(config.BLSKeys) > 0 {
		for _, v := range config.Validators {
			genesis.Keys = append(genesis.Keys, append([]byte{}, config.BLSKeys[v].Key...))
		}
	}
	cfg := jvals.Config{Genesis: genesis, Block: config.ValidatorVoteBlock.Uint64(), Epoch: config.Epoch, Depth: 3}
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
	mu    sync.Mutex
	wins  *lru.Cache
	reach *lru.Cache // head hash -> *reach
}

type reach struct {
	list []common.Address
	set  map[common.Address]struct{}
}

func newWinCache() *winCache {
	w, _ := lru.New(64)
	r, _ := lru.New(16)
	return &winCache{wins: w, reach: r}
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
		plain[i] = l.Addrs
		for j, k := range l.Keys {
			keys[l.Addrs[j]] = k
		}
	}
	var keyOf func(common.Address) []byte
	if lists[0].Keys != nil {
		keyOf = func(a common.Address) []byte { return keys[a] }
	}
	certs, err := jcert.NewWindow(plain, keyOf, genesis, "chainedhotstuff", b.chainID, b.address, b.blsKey)
	if err != nil {
		return nil, fmt.Errorf("chained hotstuff: %w", err)
	}
	w := &Win{Certs: certs, Eff: lists[0].Addrs, ID: id}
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
	st, err := w.b.stateOf(hash)
	if err != nil {
		return nil, false
	}
	win, err := w.b.window(w.b.chain.Genesis().Hash(), st.Window())
	if err != nil {
		return nil, false
	}
	return win, true
}

// After implements Windows.
func (w dynWindows) After(parent common.Hash) (*Win, bool) {
	st, err := w.b.stateOf(parent)
	if err != nil {
		return nil, false
	}
	child := w.b.sets.Preview(st, st.Rounds[0]+1)
	win, err := w.b.window(w.b.chain.Genesis().Hash(), child.Window())
	if err != nil {
		return nil, false
	}
	return win, true
}

// Reach implements Windows.
func (w dynWindows) Reach() ([]common.Address, map[common.Address]struct{}) {
	b := w.b
	head := b.chain.CurrentBlock()
	if head == nil {
		return b.config.Validators, nil
	}
	if v, ok := b.wins.reach.Get(head.Hash()); ok {
		r := v.(*reach)
		return r.list, r.set
	}
	st, err := b.stateOf(head.Hash())
	if err != nil {
		return b.config.Validators, nil
	}
	child := b.sets.Preview(st, st.Rounds[0]+1)
	list := jvals.Union(child.Window())
	r := &reach{list: list, set: make(map[common.Address]struct{}, len(list))}
	for _, a := range list {
		r.set[a] = struct{}{}
	}
	b.wins.reach.Add(head.Hash(), r)
	return r.list, r.set
}

// memberAt tells whether this node is a validator of the window of the children of the block.
func (b *Backend) memberAt(hash common.Hash) bool {
	if b.sets == nil {
		return b.index >= 0
	}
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
func (b *Backend) verifyVotes(chain consensus.ChainReader, header, parent *types.Header, parents []*types.Header, genesis common.Hash, extra *types.JolteonExtra, pr uint64) error {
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
	if err := b.sets.Verify(header, extra, pst); err != nil {
		return err
	}
	qc := extra.QC
	if number > 1 {
		pw, err := b.window(genesis, pst.Window())
		if err != nil {
			return err
		}
		if err := pw.Certs.VerifyQC(qc); err != nil {
			return err
		}
	}
	child := b.sets.Preview(pst, extra.Round)
	cw, err := b.window(genesis, child.Window())
	if err != nil {
		return err
	}
	if extra.TC != nil {
		if err := cw.Certs.VerifyTCOnly(extra.TC); err != nil {
			return err
		}
		// the QC which the TC holds is checked against the window of its block when this node has the block: it is for the
		// leader of the next round to learn of it, and what the rounds need is signed in the timeouts
		if hq := extra.TC.HighQC; hq != nil && hq.Round > 0 {
			if h := chain.GetHeaderByHash(hq.Hash); h != nil {
				hw, err := b.windowOfHeader(chain, genesis, h)
				if err != nil {
					return err
				}
				if err := hw.Certs.VerifyQC(hq); err != nil {
					return err
				}
			}
		}
	}
	if header.Coinbase != cw.Leader(extra.Round) {
		return errInvalidLeader
	}
	return nil
}

func (b *Backend) windowOfHeader(chain consensus.ChainReader, genesis common.Hash, h *types.Header) (*Win, error) {
	st, err := b.sets.At(chain, h, nil)
	if err != nil {
		return nil, err
	}
	return b.window(genesis, st.Window())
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
