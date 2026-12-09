package clique

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// A block sealed with a wallet's signing function, which hashes the data it is
// given, has to be recognised as its signer's. It was not: the engine passed the
// hash, so it was hashed twice and no Clique chain got past block 1.
func TestSealedBlockHasItsSigner(t *testing.T) {
	key, _ := crypto.GenerateKey()
	signer := crypto.PubkeyToAddress(key.PublicKey)
	db := rawdb.NewMemoryDatabase()
	genesis := &core.Genesis{
		Config:    params.AllCliqueProtocolChanges,
		ExtraData: append(append(make([]byte, extraVanity), signer[:]...), make([]byte, extraSeal)...),
	}
	parent := genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	config := *params.AllCliqueProtocolChanges
	config.Clique = &params.CliqueConfig{Period: 1, Epoch: 30000}
	engine := New(config.Clique, db)
	chain, err := core.NewBlockChain(db, nil, &config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	engine.Authorize(signer, func(_ accounts.Account, _ string, data []byte) ([]byte, error) {
		return crypto.Sign(crypto.Keccak256(data), key) // as a keystore wallet does
	})
	header := &types.Header{ParentHash: parent.Hash(), Number: big.NewInt(1), GasLimit: parent.GasLimit(), UncleHash: types.EmptyUncleHash}
	require.NoError(t, engine.Prepare(chain, header))

	sealed, err := engine.Seal(chain, types.NewBlockWithHeader(header), nil)
	require.NoError(t, err)
	require.NotNil(t, sealed)

	author, err := engine.Author(sealed.Header())
	require.NoError(t, err)
	assert.Equal(t, signer, author)
	// go-ethereum 1.10.10 (#23100): verifySeal takes the snapshot of the parent
	snap, err := engine.snapshot(chain, 0, sealed.Header().ParentHash, nil)
	require.NoError(t, err)
	assert.NoError(t, engine.verifySeal(snap, sealed.Header(), nil))
}
