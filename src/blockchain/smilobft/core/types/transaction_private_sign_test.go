package types

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sender of a private transaction is recovered from the hash of Homestead, so that is the hash every
// signer has to sign: with the one of EIP-155 the transaction is signed for an account nobody has.
func TestPrivateTransactionHasItsSenderWhateverSignerSigns(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	signers := map[string]Signer{
		"eip155":    NewEIP155Signer(big.NewInt(10)),
		"latest":    LatestSignerForChainID(big.NewInt(10)),
		"homestead": HomesteadSigner{},
		"private":   QuorumPrivateTxSigner{},
	}
	for name, signer := range signers {
		// enough of them that both parities of v are tried
		for nonce := uint64(0); nonce < 8; nonce++ {
			tx := NewTransaction(nonce, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
			tx.SetPrivate()
			signed, err := SignTx(tx, signer, key)
			require.NoError(t, err, name)
			assert.True(t, signed.IsPrivate(), "%s %d", name, nonce)
			for other, recover := range signers {
				sender, err := Sender(recover, signed)
				require.NoError(t, err, "%s %d, %s", name, nonce, other)
				assert.Equal(t, from, sender, "signed by %s, recovered by %s, nonce %d", name, other, nonce)
			}
		}
	}
}
