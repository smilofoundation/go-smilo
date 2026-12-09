package eth

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
)

// blobPoolChain gives the blob pool (EIP-4844) the chain. The chain has a private state beside the public one,
// and the blob pool, which is go-ethereum's, only knows the public one: a blob transaction is a public one.
type blobPoolChain struct {
	*core.BlockChain
}

// StateAt returns the public state of the given root.
func (c *blobPoolChain) StateAt(root common.Hash) (*state.StateDB, error) {
	statedb, _, err := c.BlockChain.StateAt(root)
	return statedb, err
}
