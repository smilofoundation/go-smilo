package types

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A private transaction with no gas price has a tip of 0 under any base fee, not a negative one: the
// miner keeps it, behind the public transactions of other senders which pay (#290).
func TestMinerOrderingOfAPrivateTransactionWithABaseFee(t *testing.T) {
	baseFee := big.NewInt(1000)
	privateKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	publicKey, err := crypto.GenerateKey()
	require.NoError(t, err)

	private := NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
	private.SetPrivate()
	private, err = SignTx(private, QuorumPrivateTxSigner{}, privateKey)
	require.NoError(t, err)
	require.True(t, private.IsPrivate())
	signer := NewEIP155Signer(big.NewInt(10))
	public, err := SignTx(NewTransaction(0, common.Address{1}, new(big.Int), 21000, big.NewInt(1001), nil), signer, publicKey)
	require.NoError(t, err)

	tip, err := private.EffectiveGasTip(baseFee)
	require.NoError(t, err)
	assert.Zero(t, tip.Sign())
	assert.Zero(t, private.EffectiveGasTipValue(baseFee).Sign())
	assert.Equal(t, -1, private.EffectiveGasTipCmp(public, nil), "below the public one")

	free := NewTransaction(0, common.Address{1}, new(big.Int), 21000, new(big.Int), nil)
	free, err = SignTx(free, signer, publicKey)
	require.NoError(t, err)
	_, err = free.EffectiveGasTip(baseFee)
	assert.Equal(t, ErrGasFeeCapTooLow, err, "a public transaction with no price stays below the base fee")

	privateSender, publicSender := crypto.PubkeyToAddress(privateKey.PublicKey), crypto.PubkeyToAddress(publicKey.PublicKey)
	set := NewTransactionsByPriceAndNonce(signer, map[common.Address][]*Transaction{
		privateSender: {private},
		publicSender:  {public},
	}, baseFee)
	require.NotNil(t, set.Peek())
	assert.Equal(t, public.Hash(), set.Peek().Hash())
	set.Shift()
	require.NotNil(t, set.Peek(), "the private transaction is kept")
	assert.Equal(t, private.Hash(), set.Peek().Hash())
}
