package monadbft

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Win is the validators which certify around a block: the lists of the window (a certificate needs a quorum in each), the list in effect
// (the leaders of the views come from it), and the chain which checks the certificates of the window.
type Win struct {
	Chain types.MonadChain     // the chain of the window: Validators are the list in effect, Lists the window, Certs the BLS certifier of it
	Certs *monadcert.Certifier // nil on a chain without BLS keys
	ID    common.Hash          // of the lists and their keys
	// RepOn says the chain has a leader reputation: the leader is not a function of the window alone (Leaders), and Leader gives nobody
	// unless LeaderFn is set (a window which a resolver made for a block, for the evidence)
	RepOn    bool
	LeaderFn func(view uint64) common.Address
}

// Eff is the list in effect: the leaders come from it.
func (w *Win) Eff() []common.Address { return w.Chain.Validators }

// Union are the validators of every list of the window.
func (w *Win) Union() []common.Address { return w.Chain.Union() }

// Leader is the leader of the view among the validators in effect: the rotation. On a chain with a leader reputation the leader comes from
// the ancestors of the block (Leaders) and this gives the zero address, so a place which was missed shows as nobody leading.
func (w *Win) Leader(view uint64) common.Address {
	if w.LeaderFn != nil {
		return w.LeaderFn(view)
	}
	if w.RepOn {
		return common.Address{}
	}
	return w.Chain.Leader(view)
}

// Has tells whether the validator is in a list of the window.
func (w *Win) Has(a common.Address) bool {
	for _, l := range w.lists() {
		for _, v := range l {
			if v == a {
				return true
			}
		}
	}
	return false
}

func (w *Win) lists() [][]common.Address {
	if len(w.Chain.Lists) > 0 {
		return w.Chain.Lists
	}
	return [][]common.Address{w.Chain.Validators}
}

// F is the most faults any list of the window tolerates.
func (w *Win) F() int {
	f := 0
	for _, l := range w.lists() {
		if x := (len(l) - 1) / 3; x > f {
			f = x
		}
	}
	return f
}

// Holds tells whether the signers hold a quorum in every list of the window.
func (w *Win) Holds(signed map[common.Address]bool) bool { return types.ListsHolder(w.lists())(signed) }

// Windows is what the core needs of a chain whose validators change. A host which does not have it has the validators of the genesis for
// good (fixedWindows).
type Windows interface {
	// Of is the window of the block with this hash (the one whose quorums certify it), false if the block is not known.
	Of(hash common.Hash) (*Win, bool)
	// After is the window of a block which extends the block with this hash and carries a QC of the view qcView for it (its leaders, the
	// quorums of a TC or an NEC which have the block as their anchor), false if the block is not known. The view matters: see
	// types.MonadWindows.
	After(hash common.Hash, qcView uint64) (*Win, bool)
	// Head is the window of the children of the head of the chain whatever QC they carry: the validators this node talks to (the lists in
	// effect and pending, the ones which no commit has taken away yet).
	Head() *Win
	// Descends tells whether the block is the final block or one of its descendants: a certificate of another branch is no more taken (the
	// final block is never undone).
	Descends(hash common.Hash) bool
}

// fixedWindows is the validators of the genesis for every block.
type fixedWindows struct{ win *Win }

func (f fixedWindows) Of(common.Hash) (*Win, bool)            { return f.win, true }
func (f fixedWindows) After(common.Hash, uint64) (*Win, bool) { return f.win, true }
func (f fixedWindows) Head() *Win                             { return f.win }
func (f fixedWindows) Descends(common.Hash) bool              { return true }

// winAdapter is the Windows of the core as the types see them (types.MonadWindows): the flat chains of the windows.
type winAdapter struct{ w Windows }

func (a winAdapter) Of(h common.Hash) (types.MonadChain, bool) {
	w, ok := a.w.Of(h)
	if !ok {
		return types.MonadChain{}, false
	}
	return w.Chain, true
}

func (a winAdapter) After(h common.Hash, qcView uint64) (types.MonadChain, bool) {
	w, ok := a.w.After(h, qcView)
	if !ok {
		return types.MonadChain{}, false
	}
	return w.Chain, true
}

var errBlockUnknown = errors.New("monadbft: the block of the certificate is not known")

// MinQuorum is the smallest quorum of the lists of the window: a certificate needs at least that many signers, and fewer cannot hold in any
// list.
func (w *Win) MinQuorum() int {
	min := 0
	for i, l := range w.lists() {
		if q := types.JolteonQuorum(len(l)); i == 0 || q < min {
			min = q
		}
	}
	return min
}

// holdsOf tells whether the validators which are keys of m hold a quorum in every list of the window.
func holdsOf[T any](w *Win, m map[common.Address]T) bool {
	signed := make(map[common.Address]bool, len(m))
	for a := range m {
		signed[a] = true
	}
	return w.Holds(signed)
}
