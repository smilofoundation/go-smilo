package ethapi

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func pragueArgs() TransactionArgs {
	nonce, gas := hexutil.Uint64(3), hexutil.Uint64(100000)
	to := common.Address{0xbb}
	return TransactionArgs{
		From: &common.Address{0xaa}, To: &to, Nonce: &nonce, Gas: &gas, ChainID: (*hexutil.Big)(big.NewInt(1337)),
		MaxFeePerGas: (*hexutil.Big)(big.NewInt(100)), MaxPriorityFeePerGas: (*hexutil.Big)(big.NewInt(2)), Value: (*hexutil.Big)(big.NewInt(0)),
		AuthorizationList: []types.SetCodeAuthorization{{ChainID: *uint256.NewInt(1337), Address: common.Address{0xde}, Nonce: 7, V: 1}},
	}
}

// The arguments with an authorization list are a set code transaction (EIP-7702), as a message and as a transaction,
// and are not allowed for a private transaction.
func TestSetCodeTransactionArgs(t *testing.T) {
	args := pragueArgs()
	require.NoError(t, args.checkSetCode())
	tx := args.ToTransaction(types.DynamicFeeTxType)
	require.Equal(t, uint8(types.SetCodeTxType), tx.Type())
	require.Len(t, tx.SetCodeAuthorizations(), 1)
	require.Equal(t, uint64(7), tx.SetCodeAuthorizations()[0].Nonce)
	msg := args.ToMessage(big.NewInt(7), false, false)
	require.Len(t, msg.SetCodeAuthorizations, 1)

	// without them the type is the one of the fee fields
	args.AuthorizationList = nil
	require.Equal(t, uint8(types.DynamicFeeTxType), args.ToTransaction(types.DynamicFeeTxType).Type())
	require.Nil(t, args.ToMessage(big.NewInt(7), false, false).SetCodeAuthorizations)

	// private, empty, and for a contract creation: refused
	args = pragueArgs()
	args.PrivateFor = []string{"key"}
	require.Error(t, args.checkSetCode())
	args = pragueArgs()
	args.AuthorizationList = []types.SetCodeAuthorization{}
	require.Error(t, args.checkSetCode())
	args = pragueArgs()
	args.To = nil
	require.Error(t, args.checkSetCode())
}

// The RPC form of a set code transaction has its authorizations, its access list and the parity of its signature, the
// one of a header of the Prague fork has its requests hash.
func TestSetCodeTransactionRPC(t *testing.T) {
	args := pragueArgs()
	tx := args.ToTransaction(types.DynamicFeeTxType)
	config := *params.TestChainConfig
	config.LondonBlock = big.NewInt(0)
	config.CancunTime, config.PragueTime = new(uint64), new(uint64)
	rpcTx := newRPCTransaction(tx, common.Hash{1}, 5, 10, 0, big.NewInt(7), &config)
	require.Equal(t, hexutil.Uint64(types.SetCodeTxType), rpcTx.Type)
	require.Len(t, rpcTx.AuthorizationList, 1)
	require.NotNil(t, rpcTx.YParity)
	require.NotNil(t, rpcTx.Accesses)
	require.NotNil(t, rpcTx.GasFeeCap)

	requests := types.EmptyRequestsHash
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(0), RequestsHash: &requests}
	fields := RPCMarshalHeader(header)
	require.Equal(t, &requests, fields["requestsHash"])
	delete(fields, "requestsHash")
	header.RequestsHash = nil
	_, ok := RPCMarshalHeader(header)["requestsHash"]
	require.False(t, ok, "a header before Prague has no requests hash")
}
