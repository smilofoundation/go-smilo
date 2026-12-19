//go:build faulty

// This file makes a proposer faulty for the live tests. It is only compiled with "-tags faulty" and must never be part
// of a release build.

package reproposal

import (
	"os"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// FaultyProposal is the block which the node proposes in place of the one it built: with FAULTY_PROPOSAL=root one with
// a state root which the block does not execute to, signed like an honest one.
func FaultyProposal(block *types.Block) *types.Block {
	if os.Getenv("FAULTY_PROPOSAL") != "root" {
		return block
	}
	header := block.Header()
	header.Root = common.Hash{1}
	log.Warn("Faulty proposer: proposing a block with a wrong state root", "number", header.Number)
	return block.WithSeal(header)
}
