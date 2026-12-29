package chainedhotstuff

// Leader reputation (docs/chainedhotstuff.md, consensus/jvals/reputation.go): with the genesis key "leader-reputation" the leaders of the rounds
// follow a schedule over the validators in effect, with as many places for a validator as its weight, which depends on whether it authored a
// block in the window which ends at a checkpoint of the ancestors of the parent block. The leader is a function of the parent block and the round alone: the proposal of a round is judged by its own parent,
// and the votes go to the leader of the next round for the block they vote for.

import (
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

// Leaders is what a host with a leader reputation has (the core uses it when ReputationOn): the leader of a round for a child of the
// block with this hash, false when the block or a header of its window is not available (no verdict: the block is taken again when it
// is there). Windows keep answering for every block on a chain of fixed validators, which the certificates need; only the leader needs
// the ancestors.
type Leaders interface {
	ReputationOn() bool
	LeaderAfter(parent common.Hash, round uint64) (common.Address, bool)
}

// repSlot is the place of the schedule which the round reads: the round halved, as chained HotStuff leads two rounds in a row (the votes go to the leader of
// the next round, and a commit takes three certified rounds in a row: a leader keeps its pair).
func repSlot(round uint64) uint64 { return round / 2 }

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

// repLeader is the leader of the round for a child of the parent: list is the validators in effect for it (id says which list it is).
func (b *Backend) repLeader(chain consensus.ChainReader, parent *types.Header, id common.Hash, list []common.Address, round uint64, batch []*types.Header) (common.Address, bool) {
	return b.repReader().Leader(parent, id, list, repSlot(round), headerGetter(chain, batch))
}

// ReputationOn implements Leaders.
func (c *chainBackend) ReputationOn() bool { return c.b.repCfg != nil }

// LeaderAfter implements Leaders: the validators in effect after the parent come from its state when the validators vote.
func (c *chainBackend) LeaderAfter(parent common.Hash, round uint64) (common.Address, bool) {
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
		return b.repLeader(chain, h, b.fixedID, b.config.Validators, round, nil)
	}
	w, ok := dynWindows{b}.After(parent)
	if !ok {
		return common.Address{}, false
	}
	return b.repLeader(chain, h, w.ID, w.Eff, round, nil)
}
