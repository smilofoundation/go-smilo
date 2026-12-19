package ethapi

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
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
