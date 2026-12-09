package eth

import (
	"context"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// The gas an eth_call or estimate may use is capped by the node, and 0 is no cap.
// go-ethereum 1.9.16 changed the cap from a big integer, which could be absent,
// to a number: a node of go-smilo which left it out must stay uncapped.
func TestRPCGasCap(t *testing.T) {
	to := common.HexToAddress("0xaa")
	ask := func(gas *hexutil.Uint64) ethapi.CallArgs { return ethapi.CallArgs{To: &to, Gas: gas} }
	huge := hexutil.Uint64(math.MaxUint64 / 4)
	small := hexutil.Uint64(30000)

	// no cap: what the caller asks, or a very high default
	assert.Equal(t, uint64(math.MaxUint64/2), askGas(ask(nil), 0))
	assert.Equal(t, uint64(huge), askGas(ask(&huge), 0))
	// a cap holds the default and what is asked above it, and leaves the rest
	assert.Equal(t, uint64(25000000), askGas(ask(nil), 25000000))
	assert.Equal(t, uint64(25000000), askGas(ask(&huge), 25000000))
	assert.Equal(t, uint64(small), askGas(ask(&small), 25000000))

	// the default of a node of go-smilo has no cap
	assert.Equal(t, uint64(0), DefaultConfig.RPCGasCap)
}

func askGas(args ethapi.CallArgs, gasCap uint64) uint64 {
	_ = args.CallDefaults(gasCap, nil, nil)
	msg := args.ToMessage(nil, true, true)
	return msg.GasLimit
}

// An estimate which the cap does not allow is refused, with the cap in the error.
func TestEstimateGasCap(t *testing.T) {
	backend, chain, holder, _ := resultBackend(t)
	defer chain.Stop()
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	to := common.HexToAddress("0xaa")
	value := (*hexutil.Big)(big.NewInt(1))
	args := ethapi.CallArgs{From: &holder, To: &to, Value: value}

	gas, err := ethapi.DoEstimateGas(context.Background(), backend, args, latest, nil, 0)
	require.NoError(t, err)
	assert.Equal(t, hexutil.Uint64(params.TxGas), gas)

	gas, err = ethapi.DoEstimateGas(context.Background(), backend, args, latest, nil, params.TxGas)
	require.NoError(t, err)
	assert.Equal(t, hexutil.Uint64(params.TxGas), gas)

	_, err = ethapi.DoEstimateGas(context.Background(), backend, args, latest, nil, params.TxGas-1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gas required exceeds allowance (20999)")
}

// recordingBackend takes a transaction instead of a pool.
type recordingBackend struct {
	*EthAPIBackend
	sent []*types.Transaction
}

func (b *recordingBackend) SendTx(ctx context.Context, tx *types.Transaction) error {
	b.sent = append(b.sent, tx)
	return nil
}

// The fee of a transaction sent through the node is capped, in coins, and 0 is no
// cap. The cap is new in go-ethereum 1.9.16.
func TestRPCTxFeeCap(t *testing.T) {
	backend, chain, _, _ := resultBackend(t)
	defer chain.Stop()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	to := common.HexToAddress("0xaa")
	// 21000 gas at 1e12: a fee of 0.021 coins
	sign := func(price int64) *types.Transaction {
		tx, err := types.SignTx(types.NewTransaction(0, to, big.NewInt(1), params.TxGas, big.NewInt(price), nil), types.NewEIP155Signer(backend.ChainConfig().ChainID), key)
		require.NoError(t, err)
		return tx
	}

	for _, test := range []struct {
		name  string
		cap   float64
		price int64
		sent  bool
	}{
		{"fee above the cap", 0.01, 1e12, false},
		{"fee within the cap", 0.1, 1e12, true},
		{"no cap", 0, 1e15, true},
	} {
		backend.eth.config.RPCTxFeeCap = test.cap
		rec := &recordingBackend{EthAPIBackend: backend}
		_, err := ethapi.SubmitTransaction(context.Background(), rec, sign(test.price), false)
		if test.sent {
			assert.NoError(t, err, test.name)
			assert.Len(t, rec.sent, 1, test.name)
		} else {
			require.Error(t, err, test.name)
			assert.Contains(t, err.Error(), "exceeds the configured cap", test.name)
			assert.Empty(t, rec.sent, test.name)
		}
	}
}

// The fee cap holds for signing a transaction and for resending one as well, not
// only for sending: go-ethereum 1.9.17 completed what 1.9.16 began.
func TestRPCTxFeeCapOfSignAndResend(t *testing.T) {
	backend, chain, holder, _ := resultBackend(t)
	defer chain.Stop()
	backend.eth.config.RPCTxFeeCap = 0.01

	to := common.HexToAddress("0xaa")
	gas := hexutil.Uint64(params.TxGas)
	nonce := hexutil.Uint64(0)
	// 21000 gas at 1e12: a fee of 0.021 coins
	price := (*hexutil.Big)(big.NewInt(1e12))
	args := ethapi.SendTxArgs{From: &holder, To: &to, Gas: &gas, GasPrice: price, Nonce: &nonce, Value: (*hexutil.Big)(big.NewInt(1))}

	_, err := ethapi.NewTransactionAPI(backend, new(ethapi.AddrLocker)).SignTransaction(context.Background(), args)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds the configured cap")

	_, err = ethapi.NewTransactionAPI(backend, new(ethapi.AddrLocker)).Resend(context.Background(), args, price, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds the configured cap")
}

// A gas price of 2^64 or more is not free: an estimate for it has to be capped by
// what the sender can pay, as for any other price. Read as a 64 bit number the
// price was 0, the check was skipped, and the estimate failed later with an error
// about the gas of a whole block (go-ethereum 1.9.17).
func TestEstimateWithGasPriceBeyondUint64(t *testing.T) {
	backend, chain, holder, _ := resultBackend(t)
	defer chain.Stop()
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	to := common.HexToAddress("0xaa")
	value := (*hexutil.Big)(big.NewInt(1))
	price := (*hexutil.Big)(new(big.Int).Lsh(big.NewInt(1), 64))
	_, err := ethapi.DoEstimateGas(context.Background(), backend, ethapi.CallArgs{From: &holder, To: &to, Value: value, GasPrice: price}, latest, nil, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gas required exceeds allowance")
}

// go-ethereum 1.10.0 refuses a transaction without replay protection (EIP-155) over RPC,
// unless the node is started with --rpc.allow-unprotected-txs.
func TestUnprotectedTransactionsOverRPC(t *testing.T) {
	backend, chain, _, _ := resultBackend(t)
	defer chain.Stop()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	to := common.HexToAddress("0xaa")
	sign := func(signer types.Signer) *types.Transaction {
		tx, err := types.SignTx(types.NewTransaction(0, to, big.NewInt(1), params.TxGas, big.NewInt(1e9), nil), signer, key)
		require.NoError(t, err)
		return tx
	}
	unprotected := sign(types.HomesteadSigner{})
	protected := sign(types.NewEIP155Signer(backend.ChainConfig().ChainID))

	for _, test := range []struct {
		name    string
		allowed bool
		tx      *types.Transaction
		sent    bool
	}{
		{"without protection", false, unprotected, false},
		{"with protection", false, protected, true},
		{"without protection, allowed", true, unprotected, true},
	} {
		backend.allowUnprotectedTxs = test.allowed
		rec := &recordingBackend{EthAPIBackend: backend}
		_, err := ethapi.SubmitTransaction(context.Background(), rec, test.tx, false)
		if test.sent {
			assert.NoError(t, err, test.name)
			assert.Len(t, rec.sent, 1, test.name)
		} else {
			require.Error(t, err, test.name)
			assert.Contains(t, err.Error(), "only replay-protected (EIP-155) transactions allowed over RPC", test.name)
			assert.Empty(t, rec.sent, test.name)
		}
	}
}
