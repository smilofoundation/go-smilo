package cmn

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// Helpers which Autonity 1.1.1 added to its copy of the common package (go-smilo takes common from go-ethereum).

// coefficients caps in bitsize
const (
	VoteCap   = 16
	QuorumCap = 32
)

// NilValue is the hash of the nil value of a vote.
var NilValue = common.Hash{}

var (
	Big0 = big.NewInt(0)
	Big2 = big.NewInt(2)
	Big4 = big.NewInt(4)
	Big5 = big.NewInt(5)
)

// Contribution checks if any 1s in `contributing` would switch a zero bit of `contributed` to 1
func Contribution(contributing *big.Int, contributed *big.Int) *big.Int {
	notContributed := new(big.Int).Not(contributed)
	contribution := notContributed.And(notContributed, contributing)
	return contribution
}

func Max(a, b *big.Int) *big.Int {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

func Pow2(exp int) *big.Int {
	return new(big.Int).Exp(Big2, big.NewInt(int64(exp)), nil)
}
