package ethapi

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/private"
)

// A private transaction is a legacy one with gas price 0. A client which gives no price gets 0 before and
// after London; one which gives the fields of a typed transaction is refused, because the transaction would
// be sent as a public one.
func TestSetFeeDefaultsOfAPrivateTransaction(t *testing.T) {
	var (
		b     = newBackendMock()
		price = (*hexutil.Big)(big.NewInt(42))
		to    = common.Address{1}
	)
	b.config.IsSmilo = true
	private := func() *TransactionArgs {
		args := &TransactionArgs{To: &to}
		args.PrivateFor = []string{"key"}
		return args
	}
	for _, fork := range []string{"legacy", "london", "cancun"} {
		require.NoError(t, b.setFork(fork))

		args := private()
		require.NoError(t, args.setFeeDefaults(context.Background(), b, b.current), fork)
		require.NotNil(t, args.GasPrice, fork)
		assert.Zero(t, args.GasPrice.ToInt().Sign(), fork)
		assert.Nil(t, args.MaxFeePerGas, fork)
		assert.Nil(t, args.MaxPriorityFeePerGas, fork)

		args = private()
		args.GasPrice = (*hexutil.Big)(new(big.Int))
		require.NoError(t, args.setFeeDefaults(context.Background(), b, b.current), fork)

		for name, set := range map[string]func(*TransactionArgs){
			"maxFeePerGas":         func(a *TransactionArgs) { a.MaxFeePerGas = price },
			"maxPriorityFeePerGas": func(a *TransactionArgs) { a.MaxPriorityFeePerGas = price },
			"accessList":           func(a *TransactionArgs) { a.AccessList = &types.AccessList{} },
			"blobVersionedHashes":  func(a *TransactionArgs) { a.BlobHashes = []common.Hash{{1}} },
			"maxFeePerBlobGas":     func(a *TransactionArgs) { a.BlobFeeCap = price },
		} {
			args = private()
			set(args)
			err := args.setFeeDefaults(context.Background(), b, b.current)
			require.Error(t, err, "%s %s", fork, name)
			assert.Contains(t, err.Error(), "a private transaction can not have", "%s %s", fork, name)
		}
	}
}

// A chain which is not Smilo runs the hash of a private payload as a public transaction: it refuses one.
func TestPrivateArgumentsNeedASmiloChain(t *testing.T) {
	b := newBackendMock()
	args := &TransactionArgs{}
	args.PrivateFor = []string{"key"}
	assert.Equal(t, errNoPrivateTransactions, args.checkPrivate(b.config))
	b.config.IsSmilo = true
	assert.NoError(t, args.checkPrivate(b.config))
}

// postCounter is a vault which counts the payloads it was given.
type postCounter struct {
	private.BlackboxVault
	posts *int
}

func (p postCounter) PostRawTransaction([]byte, []string) ([]byte, error) {
	*p.posts++
	return []byte{1}, nil
}

// eth_sendRawPrivateTransaction sends nothing to the recipients for a transaction which would not be a
// private one, or which no block can have.
func TestSendRawPrivateTransactionRefusesBeforeTheVault(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	posts := 0
	private.VaultInstance = postCounter{posts: &posts}
	b := newBackendMock()
	b.config.IsSmilo = true
	api := &TransactionAPI{b: b}

	marked := func(price, value int64) *types.Transaction {
		tx := types.NewTransaction(0, common.Address{1}, big.NewInt(value), 100000, big.NewInt(price), []byte{1})
		tx.SetPrivate()
		return tx
	}
	for name, tx := range map[string]*types.Transaction{
		"access list":  types.NewTx(&types.AccessListTx{Data: []byte{1}, Gas: 100000}),
		"dynamic fee":  types.NewTx(&types.DynamicFeeTx{Data: []byte{1}, Gas: 100000}),
		"not marked":   types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1}),
		"a gas price":  marked(1, 0),
		"with a value": marked(0, 1),
	} {
		encoded, err := rlp.EncodeToBytes(tx)
		require.NoError(t, err, name)
		_, err = api.SendRawPrivateTransaction(context.Background(), encoded, PrivateTxArgs{PrivateFor: []string{"key"}})
		assert.Error(t, err, name)
	}
	assert.Equal(t, 0, posts)
}
