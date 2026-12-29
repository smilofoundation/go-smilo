package chainedhotstuff

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Win is the validators which certify a block: the window of the lists (a certificate needs a quorum in each), the list in effect
// (the leaders of the rounds come from it), and the certifier of the window.
type Win struct {
	Certs *jcert.Certifier
	Eff   []common.Address
	ID    common.Hash // of the lists and their keys: what a cache of verified certificates is keyed by
	// RepOn says the chain has a leader reputation: the leader is not a function of the window alone (Leaders), and Leader gives nobody
	RepOn bool
}

// Leader is the leader of the round among the validators in effect: the rotation (two rounds each). On a chain with a leader reputation the
// leader comes from the ancestors of the block (Leaders) and this gives the zero address, so a place which was missed shows as nobody leading.
func (w *Win) Leader(round uint64) common.Address {
	if len(w.Eff) == 0 || w.RepOn {
		return common.Address{}
	}
	return types.ChainedHotStuffLeader(w.Eff, round)
}

// Has tells whether the validator is in a list of the window.
func (w *Win) Has(a common.Address) bool { return w.Certs.IsValidator(a) }

// F is the most faults any list of the window tolerates.
func (w *Win) F() int {
	f := 0
	for _, l := range w.Certs.Lists() {
		if x := (len(l) - 1) / 3; x > f {
			f = x
		}
	}
	return f
}

// Windows is what the core needs of a chain whose validators change. A host which does not have it has the validators of the
// genesis for good (fixedWindows).
type Windows interface {
	// Of is the window of the block with this hash (the one whose quorums certify it), false if the block is not known.
	Of(hash common.Hash) (*Win, bool)
	// After is the window of a block which extends the block with this hash (its leaders, the quorums of a TC which has this
	// block as its highest QC), false if the block is not known.
	After(hash common.Hash) (*Win, bool)
	// Head is the window of the children of the head of the chain: the validators this node talks to.
	Head() *Win
	// Descends tells whether the block is the final block or one of its descendants: a certificate of another branch is no
	// more taken (the final block is never undone).
	Descends(hash common.Hash) bool
}

// fixedWindows is the validators of the genesis for every block.
type fixedWindows struct{ win *Win }

func (f fixedWindows) Of(common.Hash) (*Win, bool)    { return f.win, true }
func (f fixedWindows) After(common.Hash) (*Win, bool) { return f.win, true }
func (f fixedWindows) Head() *Win                     { return f.win }
func (f fixedWindows) Descends(common.Hash) bool      { return true }

var errBlockUnknown = errors.New("chained hotstuff: the block of the certificate is not known")
