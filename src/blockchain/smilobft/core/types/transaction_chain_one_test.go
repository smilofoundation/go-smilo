package types

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

// The V of an EIP-155 legacy transaction of chain ID 1 is 37 or 38, the same as the V of a private transaction
// (#297). Chain ID 1 is the one of Ethereum: it has no private transactions, so its signers read the V as a public
// signature and the sender is the key which signed.
func TestAnEIP155TransactionOfChainOneHasItsSender(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	one := big.NewInt(1)
	signers := map[string]Signer{
		"eip155": NewEIP155Signer(one),
		"london": NewLondonSigner(one),
		"cancun": NewCancunSigner(one),
		"prague": NewPragueSigner(one),
		"latest": LatestSignerForChainID(one),
		"config": LatestSigner(params.MergedTestChainConfig),
		"make":   MakeSigner(params.MergedTestChainConfig, big.NewInt(1), 0),
	}
	require.Zero(t, params.MergedTestChainConfig.ChainID.Cmp(one), "the config of the test is a chain with ID 1")
	for name, signer := range signers {
		seen := map[uint64]bool{}
		// enough of them that both parities of v are tried
		// until both parities of v are seen (the key is random: the number of transactions it takes is not fixed)
		for nonce := uint64(0); nonce < 64 && (nonce < 4 || len(seen) < 2); nonce++ {
			tx := NewTx(&LegacyTx{Nonce: nonce, To: &common.Address{1}, Gas: 21000, GasPrice: big.NewInt(1), Value: big.NewInt(1)})
			signed, err := SignTx(tx, signer, key)
			require.NoError(t, err, name)
			v, _, _ := signed.RawSignatureValues()
			require.True(t, v.Uint64() == 37 || v.Uint64() == 38, "%s: v of chain 1 is %v", name, v)
			seen[v.Uint64()] = true

			assert.False(t, signed.IsPrivateOn(one), "%s %d", name, nonce)
			assert.True(t, signed.IsPrivate(), "%s %d: the V alone has the shape of a private one", name, nonce)
			assert.True(t, signed.Protected(), "%s %d", name, nonce)
			assert.Zero(t, signed.ChainId().Cmp(one), "%s %d", name, nonce)
			for other, recover := range signers {
				sender, err := Sender(recover, signed)
				require.NoError(t, err, "%s %d, %s", name, nonce, other)
				assert.Equal(t, from, sender, "signed by %s, recovered by %s, nonce %d", name, other, nonce)
			}
			// what is signed is what the chain 1 of go-ethereum signs, whatever signer hashes it
			assert.Equal(t, tx.inner.sigHash(one), signer.Hash(signed), "%s %d", name, nonce)
			assert.Equal(t, tx.inner.sigHash(one), NewEIP155Signer(one).Hash(signed), "%s %d", name, nonce)
		}
		assert.Len(t, seen, 2, "%s: both v values (37 and 38) were tried", name)
	}
}

// The signer of another chain still reads V 37 and 38 as private, whatever the other chain is: the private
// transactions of a Smilo chain do not change.
func TestAPrivateTransactionOfAnotherChainIsStillPrivate(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	for _, id := range []int64{2, 10, 20080914} {
		signer := NewEIP155Signer(big.NewInt(id))
		for nonce := uint64(0); nonce < 8; nonce++ {
			tx := NewTransaction(nonce, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
			tx.SetPrivate()
			signed, err := SignTx(tx, signer, key)
			require.NoError(t, err)
			assert.True(t, signed.IsPrivate())
			assert.True(t, signed.IsPrivateOn(big.NewInt(id)), "chain %d", id)
			sender, err := Sender(signer, signed)
			require.NoError(t, err)
			assert.Equal(t, from, sender, "chain %d nonce %d", id, nonce)
		}
	}
}

func TestIsPrivateOn(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	private := NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
	private.SetPrivate()
	private, err = SignTx(private, NewEIP155Signer(big.NewInt(10)), key)
	require.NoError(t, err)
	public, err := SignTx(NewTransaction(0, common.Address{1}, new(big.Int), 21000, big.NewInt(1), nil), NewEIP155Signer(big.NewInt(10)), key)
	require.NoError(t, err)
	typed, err := SignTx(NewTx(&DynamicFeeTx{ChainID: big.NewInt(1), Gas: 21000, GasFeeCap: big.NewInt(1), GasTipCap: big.NewInt(1)}), NewLondonSigner(big.NewInt(1)), key)
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		tx      *Transaction
		chainID *big.Int
		want    bool
	}{
		{"private on its chain", private, big.NewInt(10), true},
		{"private, no chain known", private, nil, true},
		{"private, read on chain 1", private, big.NewInt(1), false},
		{"public on chain 10", public, big.NewInt(10), false},
		{"typed on chain 1", typed, big.NewInt(1), false},
		{"typed, no chain known", typed, nil, false},
	} {
		assert.Equal(t, tc.want, tc.tx.IsPrivateOn(tc.chainID), tc.name)
	}
	assert.EqualValues(t, 1, params.EthereumChainID)
}

// Transaction.From reads the V of the transaction alone, with no chain: 37 and 38 are a private transaction there, as
// before (the node permission check of a send used it). The sender of a chain is for Sender with its signer.
func TestFromOfAPrivateTransactionIsItsSender(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	for nonce := uint64(0); nonce < 8; nonce++ {
		tx := NewTransaction(nonce, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
		tx.SetPrivate()
		signed, err := SignTx(tx, NewEIP155Signer(big.NewInt(10)), key)
		require.NoError(t, err)
		got, err := signed.GetFrom()
		require.NoError(t, err)
		assert.Equal(t, strings.ToLower(from.Hex()[2:]), got, "nonce %d", nonce)
		assert.Equal(t, from, signed.From(), "nonce %d", nonce)
	}
}
