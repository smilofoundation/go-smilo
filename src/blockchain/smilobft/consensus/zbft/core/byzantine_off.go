//go:build !faulty

package core

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// byzantinePrevote does nothing in a normal build: the build of the byzantine test (tag faulty) has a node which signs a second prevote.
func (c *Prevoter) byzantinePrevote(_ *message.Prevote, _ *types.CommitteeMember) {}

// byzantineValue does nothing in a normal build.
func (c *Prevoter) byzantineValue(value common.Hash) common.Hash { return value }
