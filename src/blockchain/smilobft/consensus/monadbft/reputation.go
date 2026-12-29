package monadbft

// Leader reputation (docs/monadbft.md, consensus/jvals/reputation.go): with the genesis key "leader-reputation" the leaders of the views
// follow a schedule over the validators in effect, with as many places for a validator as its weight, which depends on whether it authored
// a block in the window which ends at a checkpoint of the ancestors of the parent block. The leader is a function of the parent block, the
// QC view (which says the list in effect on a chain whose validators change) and the view alone: a proposal is judged by its own parent, the
// votes go to the leader of the next view for the block they vote for, a TC names the leader by the block its high QC or its high tip stands on.

import (
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

// Leaders is what a host with a leader reputation has (the core uses it when ReputationOn): the leader of a view for a child of the block
// with this hash which carries a QC of the view qcView, false when the block or a header of its window is not available (no verdict: the
// block is taken again when it is there). Windows keep answering for every block on a chain of fixed validators, which the certificates
// need; only the leader needs the ancestors.
type Leaders interface {
	ReputationOn() bool
	LeaderAfter(parent common.Hash, qcView, view uint64) (common.Address, bool)
}

// repSlot is the place of the schedule which the view reads.
func repSlot(view uint64) uint64 { return view }

// repReader is the reader of the chain, made on the first use.
func (b *Backend) repReader() *jvals.RepReader {
	b.repOnce.Do(func() { b.rep = jvals.NewRepReader(*b.repCfg) })
	return b.rep
}

// headerGetter reads the headers of the chain by hash, the headers of a batch which is checked before it is in the chain first.
func headerGetter(chain consensus.ChainReader, batch []*types.Header) jvals.HeaderOf {
	return func(hash common.Hash, number uint64) *types.Header {
		if len(batch) > 0 {
			if first := batch[0].Number.Uint64(); number >= first && number-first < uint64(len(batch)) {
				if h := batch[number-first]; h.Number.Uint64() == number && h.Hash() == hash {
					return h
				}
			}
		}
		return chain.GetHeader(hash, number)
	}
}

// repLeader is the leader of the view for a child of the parent: list is the validators in effect for it (id says which list it is).
func (b *Backend) repLeader(chain consensus.ChainReader, parent *types.Header, id common.Hash, list []common.Address, view uint64, batch []*types.Header) (common.Address, bool) {
	return b.repReader().Leader(parent, id, list, repSlot(view), headerGetter(chain, batch))
}

// ReputationOn implements Leaders.
func (c *chainBackend) ReputationOn() bool { return c.b.repCfg != nil }

// LeaderAfter implements Leaders: the validators in effect after the parent with this QC view come from the state of the chain when the
// validators vote.
func (c *chainBackend) LeaderAfter(parent common.Hash, qcView, view uint64) (common.Address, bool) {
	b := c.b
	chain := b.chain
	if chain == nil || b.repCfg == nil {
		return common.Address{}, false
	}
	h := chain.GetHeaderByHash(parent)
	if h == nil {
		return common.Address{}, false
	}
	if b.sets == nil {
		return b.repLeader(chain, h, b.fixedID, b.config.Validators, view, nil)
	}
	w, ok := dynWindows{b}.After(parent, qcView)
	if !ok {
		return common.Address{}, false
	}
	return b.repLeader(chain, h, w.ID, w.Eff(), view, nil)
}
