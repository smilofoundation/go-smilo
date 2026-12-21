package eth

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/private"
)

// leftItsVault says that the node has the private state of a party, at the head
// whose public root this is, and no vault is configured.
func leftItsVault(db ethdb.Database, root common.Hash) bool {
	if private.VaultInstance != nil {
		return false
	}
	privateRoot := rawdb.GetPrivateStateRoot(db, root)
	return privateRoot != (common.Hash{}) && privateRoot != types.EmptyRootHash
}
