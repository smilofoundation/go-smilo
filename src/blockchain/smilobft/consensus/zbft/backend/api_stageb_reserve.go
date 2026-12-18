package backend

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// StageBReserve is the coin of the staking account of a stage B chain and what it is owed to, read at one block: the account holds the
// shielded coin of the notes (the penalised coin stays in it, locked), the pools of the terms, the bonds of the accusations which wait for an
// answer, and the part of the rewards which is counted apart (`rewards`: the counter of the pools). `Whole` says that nothing is owed
// which the account does not hold, and `Exact` that the account holds no more than is owed (a coin sent to the account by SELFDESTRUCT makes it
// hold more: the chain does not refuse it, and no test of a live chain gives any).
type StageBReserve struct {
	StageBBlock
	Held     *hexutil.Big `json:"held"`     // the balance of the account at the block
	Shielded *hexutil.Big `json:"shielded"` // the notes
	Pools    *hexutil.Big `json:"pools"`    // the pools of the terms 0 to the term of the next block + 2, less the reserve of an open settlement (it is in the notes too)
	Rewards  *hexutil.Big `json:"rewards"`  // the counter of the pools (it must be the same as pools)
	Bonds    *hexutil.Big `json:"bonds"`    // the bonds of the open accusations
	Whole    bool         `json:"whole"`    // held >= shielded + pools + bonds
	Exact    bool         `json:"exact"`    // held == shielded + pools + bonds, and the counter of the pools is the sum of the pools
}

// reserveOf reads the reserve of a stage B ledger state; held is the balance of the account at that block. The reserve of an open settlement
// (staking.SettlementReserve) is in Shielded and still in the pool of its term, so it is taken out of the pools once.
func reserveOf(db staking.StateDB, p *staking.Params, shielded, held *big.Int, term uint64) (pools, rewards, bonds *big.Int, whole, exact bool) {
	pools = new(big.Int)
	for k := uint64(0); k <= term+2; k++ {
		pools.Add(pools, staking.RewardPool(db, k))
	}
	pools.Sub(pools, staking.SettlementReserve(db))
	totals := staking.ReadTotals(db)
	rewards, bonds = totals.Rewards, totals.Bonds
	owed := new(big.Int).Add(shielded, pools)
	owed.Add(owed, bonds)
	return pools, rewards, bonds, held.Cmp(owed) >= 0, held.Cmp(owed) == 0 && rewards.Cmp(pools) == 0
}

// GetStageBReserve is the reserve of the staking account at a block (the head when none is named): the balance, the counters and the pools
// all of one block, so a caller can check at every block of a run that the account holds what it owes. It reads one slot for each term from the
// first to the next one plus two (a pool of an old term can be filled by an innocence bond after its settlement), so its cost grows with the age
// of the chain in terms.
func (api *API) GetStageBReserve(at *rpc.BlockNumberOrHash) (*StageBReserve, error) {
	v, err := api.stageBAt(at)
	if err != nil {
		return nil, err
	}
	b, ok := v.db.(interface {
		GetBalance(common.Address) *uint256.Int
	})
	if !ok {
		return nil, errors.New("zbft: the state of the block has no balances")
	}
	held := b.GetBalance(staking.Address).ToBig()
	shielded := v.l.Shielded()
	pools, rewards, bonds, whole, exact := reserveOf(v.db, v.p, shielded, held, v.p.TermOf(v.header.Number.Uint64()+1))
	return &StageBReserve{StageBBlock: v.block(), Held: (*hexutil.Big)(held), Shielded: (*hexutil.Big)(shielded), Pools: (*hexutil.Big)(pools),
		Rewards: (*hexutil.Big)(rewards), Bonds: (*hexutil.Big)(bonds), Whole: whole, Exact: exact}, nil
}
