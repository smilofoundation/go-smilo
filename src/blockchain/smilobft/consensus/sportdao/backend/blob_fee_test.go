package backend

import (
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/contracts/autonity/redistributiontest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The fees of the blobs of a block go to the Autonity contract, which shares them with the stake holders as it shares
// the fees of the gas (#289).
func TestBlobFeesAreShared(t *testing.T) {
	key, _ := crypto.GenerateKey()
	chain, engine, err := newBlockChainWithGenesis(1, func(genesis *core.Genesis) {
		redistributiontest.Genesis(genesis, key)
	})
	require.NoError(t, err)
	redistributiontest.BlobFees(t, chain, engine, key, engine.Address(), func(parent *types.Block) *types.Header {
		return makeHeader(parent, engine.config)
	})
}
