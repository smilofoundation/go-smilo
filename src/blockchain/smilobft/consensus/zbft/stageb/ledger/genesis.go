package ledger

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

// InitGenesis writes the notes of the genesis: the commitments go into the tree in order, the keys of the term 0 are registered (each
// proof of possession is over the commitment of its note), L is the number of notes and Shielded the coin of the notes (the caller
// gives the reserved account that balance: it is taken from nothing, as the stake of stage A). The root of the tree is sealed, so the
// first proofs can name it. It returns the coin of the notes.
func InitGenesis(db staking.StateDB, p *staking.Params) (*big.Int, error) {
	l, err := New(db, p, nil)
	if err != nil {
		return nil, err
	}
	if l.tree.Count() != 0 {
		return nil, errAlreadyStarted
	}
	staking.Init(db)
	for i, n := range l.cfg.Notes {
		commit, err := l.element(n.Commit)
		if err != nil {
			return nil, fmt.Errorf("the genesis note %d: %w", i, err)
		}
		if _, _, err := l.tree.Append(commit); err != nil {
			return nil, fmt.Errorf("the genesis note %d: %w", i, ErrTreeCapacity)
		}
		if n.Key != nil {
			k := staking.AnonKey{Seal: n.Key.Seal, BLS: n.Key.BLS, POP: n.Key.POP}
			if err := staking.InitGenesisAnonKey(db, p, common.BytesToHash(n.Commit), k); err != nil {
				return nil, fmt.Errorf("the genesis note %d: %w", i, err)
			}
		}
	}
	count := uint64(len(l.cfg.Notes))
	if count > stageb.MaxKeys {
		return nil, ErrFull
	}
	l.cnt.SetLive(count)
	coin := new(big.Int).Mul(p.SeatSize, new(big.Int).SetUint64(count))
	if err := l.cnt.AddShielded(coin); err != nil {
		return nil, err
	}
	l.tree.Seal()
	return coin, nil
}
