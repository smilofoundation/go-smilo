package ethapi

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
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

// PostRawTransaction answers the key it was given: a vault which keeps the key of a raw transaction.
func (p postCounter) PostRawTransaction(key []byte, _ []string) ([]byte, error) {
	*p.posts++
	return key, nil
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

// hashVault is a vault which answers every payload with the same hash.
type hashVault struct{ private.BlackboxVault }

var vaultHash = []byte{0xaa, 0xbb}

func (hashVault) Post([]byte, string, []string) ([]byte, error)             { return vaultHash, nil }
func (hashVault) StoreRaw([]byte, string) ([]byte, error)                   { return vaultHash, nil }
func (hashVault) PostRawTransaction(key []byte, _ []string) ([]byte, error) { return key, nil }

// The payload of a private transaction goes to the vault and the transaction has the hash. A request
// may name the payload "data" or "input": it must not stay in either, the transaction is public.
func TestPrivatePayloadIsNotInTheTransaction(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = hashVault{}

	payload := hexutil.Bytes{1, 2, 3}
	for name, set := range map[string]func(*TransactionArgs){
		"data":  func(a *TransactionArgs) { a.Data = &payload },
		"input": func(a *TransactionArgs) { a.Input = &payload },
		"both":  func(a *TransactionArgs) { a.Data, a.Input = &payload, &payload },
	} {
		for _, send := range []bool{true, false} {
			args := &TransactionArgs{}
			args.PrivateFor = []string{"key"}
			set(args)
			require.NoError(t, args.setPrivateTransactionHash(send), name)
			assert.Equal(t, vaultHash, args.data(), "%s, send %v", name, send)
		}
	}
}

// sentTxs is a backend which keeps the transactions it is given.
type sentTxs struct {
	*backendMock
	sent []*types.Transaction
}

func (b *sentTxs) SendTx(_ context.Context, tx *types.Transaction) error {
	b.sent = append(b.sent, tx)
	return nil
}

// A transaction signed without a chain id (v 27 or 28), as the common libraries of the web do it,
// signs the hash which a private one signs: eth_sendRawPrivateTransaction marks it as private. One
// signed for a chain id would be another sender once marked, so it is refused.
func TestSendRawPrivateTransactionMarksAnUnprotectedOne(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = hashVault{}
	b := &sentTxs{backendMock: newBackendMock()}
	b.config.IsSmilo = true
	api := &TransactionAPI{b: b}
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)

	send := func(signer types.Signer, nonce uint64) (common.Hash, error) {
		tx := types.NewTransaction(nonce, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1})
		if _, ok := signer.(types.QuorumPrivateTxSigner); ok {
			tx.SetPrivate()
		}
		signed, err := types.SignTx(tx, signer, key)
		require.NoError(t, err)
		encoded, err := rlp.EncodeToBytes(signed)
		require.NoError(t, err)
		return api.SendRawPrivateTransaction(context.Background(), encoded, PrivateTxArgs{PrivateFor: []string{"key"}})
	}
	// enough of them that both parities of v are tried
	for name, signer := range map[string]types.Signer{"no chain id": types.HomesteadSigner{}, "private": types.QuorumPrivateTxSigner{}} {
		for nonce := uint64(0); nonce < 16; nonce++ {
			hash, err := send(signer, nonce)
			require.NoError(t, err, "%s %d", name, nonce)
			tx := b.sent[len(b.sent)-1]
			assert.True(t, tx.IsPrivate(), "%s %d", name, nonce)
			assert.Equal(t, tx.Hash(), hash, "%s %d", name, nonce)
			sender, err := types.Sender(types.QuorumPrivateTxSigner{}, tx)
			require.NoError(t, err)
			assert.Equal(t, from, sender, "%s %d", name, nonce)
		}
	}

	sent := len(b.sent)
	_, err = send(types.NewEIP155Signer(big.NewInt(42)), 0)
	assert.Error(t, err)
	assert.Equal(t, sent, len(b.sent))
}

// pendingTxs is a backend with transactions waiting in its pool.
type pendingTxs struct {
	*backendMock
	pending types.Transactions
}

func (b pendingTxs) GetPoolTransactions() (types.Transactions, error) { return b.pending, nil }

// eth_resend without privateFor is a public transaction: it does not stand for a private one which waits,
// whose hash of the vault it would then run as public data.
func TestResendDoesNotMakeAPrivateTransactionPublic(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	to := common.Address{1}
	waiting := types.NewTransaction(3, to, new(big.Int), 100000, new(big.Int), []byte{0xaa})
	waiting.SetPrivate()
	signed, err := types.SignTx(waiting, types.QuorumPrivateTxSigner{}, key)
	require.NoError(t, err)

	mock := newBackendMock()
	mock.config.IsSmilo = true
	require.NoError(t, mock.setFork("legacy"))
	api := &TransactionAPI{b: pendingTxs{mock, types.Transactions{signed}}}

	from, nonce, gas, data := crypto.PubkeyToAddress(key.PublicKey), hexutil.Uint64(3), hexutil.Uint64(100000), hexutil.Bytes{0xaa}
	_, err = api.Resend(context.Background(), TransactionArgs{
		From: &from, To: &to, Nonce: &nonce, Gas: &gas, Data: &data, GasPrice: new(hexutil.Big),
	}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// otherKeyVault sends the payload under a key of its own, as a vault which makes the payload again does.
type otherKeyVault struct {
	private.BlackboxVault
	posts *int
}

func (v otherKeyVault) PostRawTransaction([]byte, []string) ([]byte, error) {
	*v.posts++
	return []byte{0xde, 0xad}, nil
}

// The recipients have the payload under the key which the vault answers. When it is not the key of the transaction, no party
// can read what the transaction runs: it is not sent to the pool.
func TestSendRawPrivateTransactionNeedsTheVaultToKeepTheKey(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	posts := 0
	b := &sentTxs{backendMock: newBackendMock()}
	b.config.IsSmilo = true
	api := &TransactionAPI{b: b}
	key, err := crypto.GenerateKey()
	require.NoError(t, err)

	send := func() (common.Hash, error) {
		tx := types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), vaultHash)
		signed, err := types.SignTx(tx, types.HomesteadSigner{}, key)
		require.NoError(t, err)
		encoded, err := rlp.EncodeToBytes(signed)
		require.NoError(t, err)
		return api.SendRawPrivateTransaction(context.Background(), encoded, PrivateTxArgs{PrivateFor: []string{"key"}})
	}

	private.VaultInstance = otherKeyVault{posts: &posts}
	_, err = send()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dead", "the error shows the key of the vault")
	assert.Contains(t, err.Error(), "aabb", "and the one of the transaction")
	assert.Equal(t, 1, posts)
	assert.Empty(t, b.sent, "nothing was sent to the pool")

	private.VaultInstance = hashVault{}
	_, err = send()
	require.NoError(t, err)
	assert.Len(t, b.sent, 1)
}
