//go:build !faulty

package reproposal

import "go-smilo/src/blockchain/smilobft/core/types"

// FaultyProposal is where the live tests change what a node proposes (a geth built with the tag faulty, faulty_on.go).
func FaultyProposal(block *types.Block) *types.Block { return block }
