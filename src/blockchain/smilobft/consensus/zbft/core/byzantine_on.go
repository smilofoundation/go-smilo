//go:build faulty

package core

import (
	"os"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// byzantinePrevote is the fault of the byzantine end to end test (a build with the tag faulty, and ZBFT_BYZANTINE=prevote in the
// environment of the node): after its prevote the node signs and sends a second one for the same height and round with another value, the
// equivocation which the detector of the others must find, send as evidence and have punished. Never in a normal build.
//
// ZBFT_BYZANTINE_FROM=<height> (optional) keeps the node honest below that height: a test which needs coin in the reward pool before the
// first report, or the registrations of a stage B chain mined first, starts the fault later.
func (c *Prevoter) byzantinePrevote(first *message.Prevote, self *types.CommitteeMember) {
	if os.Getenv("ZBFT_BYZANTINE") != "prevote" {
		return
	}
	if !byzantineStarted(c.Height().Uint64()) {
		return
	}
	other := crypto.Keccak256Hash(first.Value().Bytes(), []byte("byzantine"))
	second := message.NewPrevote(c.Round(), c.Height().Uint64(), other, c.backend.Sign, self, c.CommitteeSet().Committee().Len())
	c.logger.Warn("Byzantine: a second prevote for the same height and round", "height", c.Height().Uint64(), "round", c.Round(), "value", other)
	c.Broadcaster().Broadcast(second)
}

// byzantineValue is the second fault of the test of the rules: with ZBFT_BYZANTINE=prevote-unknown the node prevotes a value no
// proposal was made for (a prevote the rules of the paper forbid: PVN), which it can not justify when it is accused (ZBFT_BYZANTINE_FROM
// applies to it too).
func (c *Prevoter) byzantineValue(value common.Hash) common.Hash {
	if os.Getenv("ZBFT_BYZANTINE") != "prevote-unknown" || value == (common.Hash{}) || !byzantineStarted(c.Height().Uint64()) {
		return value
	}
	return crypto.Keccak256Hash(value.Bytes(), []byte("byzantine-unknown"))
}

// byzantineStarted says whether the fault is on at a height: always, unless ZBFT_BYZANTINE_FROM names a height above it (a value which is
// not a number is ignored).
func byzantineStarted(height uint64) bool {
	from, err := strconv.ParseUint(os.Getenv("ZBFT_BYZANTINE_FROM"), 10, 64)
	return err != nil || height >= from
}
