package ledger

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
)

// The read side of the ledger: what a wallet needs to fill the public inputs of its proofs and to rebuild the paths. Nothing here writes.

// Domain is the domain of the nullifiers of the chain (a public input of register, exit, bond and unshield).
func (l *Ledger) Domain() common.Hash { return common.Hash(l.domain.Bytes()) }

// RelayFee is the fee a relayer is paid from the note it serves.
func (l *Ledger) RelayFee() *big.Int { return new(big.Int).Set(l.cfg.RelayFee) }

// RegMargin is the reg-margin of the genesis.
func (l *Ledger) RegMargin() uint64 { return l.cfg.RegMargin }

// NewNotesOpen tells if a deposit or a bond is accepted in the block at height (the reg-margin rule closes them at the end of a window).
func (l *Ledger) NewNotesOpen(height uint64) bool { return !l.closedForNewNotes(height) }

// GenesisNotes are the commitments of the genesis notes, in the order of the tree: they are the first leaves of the tree and no log
// tells of them (the genesis runs no transaction).
func (l *Ledger) GenesisNotes() []common.Hash {
	out := make([]common.Hash, len(l.cfg.Notes))
	for i, n := range l.cfg.Notes {
		out[i] = common.BytesToHash(n.Commit)
	}
	return out
}

// Verdicts is the verdict lists and their accumulator, read only.
func (l *Ledger) Verdicts() *stageb.Verdicts { return l.verd }

// VerdictAcc is the root of the accumulator (the public input verdictAcc).
func (l *Ledger) VerdictAcc() common.Hash { a := l.verd.Acc(); return common.Hash(a.Bytes()) }

// IsKnownRoot tells if a root is one of the sealed roots of the ring. A word which is not a canonical field element is an error.
func (l *Ledger) IsKnownRoot(root common.Hash) (bool, error) {
	e, err := l.element(root[:])
	if err != nil {
		return false, fmt.Errorf("%w: the root is not a field element", ErrInput)
	}
	return l.tree.IsKnownRoot(e), nil
}
