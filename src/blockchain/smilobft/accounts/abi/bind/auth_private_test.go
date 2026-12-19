package bind_test

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// A contract binding with PrivateFor signs a private transaction with the signer of the options: the one for a
// chain ID has to give the sender of the key.
func TestKeyedTransactorWithChainIDSignsAPrivateTransaction(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	opts, err := bind.NewKeyedTransactorWithChainID(key, big.NewInt(10))
	require.NoError(t, err)

	tx := types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
	tx.SetPrivate()
	signed, err := opts.Signer(types.HomesteadSigner{}, opts.From, tx)
	require.NoError(t, err)

	sender, err := types.Sender(types.QuorumPrivateTxSigner{}, signed)
	require.NoError(t, err)
	assert.Equal(t, opts.From, sender)
}
