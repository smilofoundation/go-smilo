package bind_test

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	ethereum "go-smilo/src/blockchain/smilobft"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// sendRecorder is a backend which keeps the transaction it is given.
type sendRecorder struct {
	sent *types.Transaction
}

func (r *sendRecorder) PendingCodeAt(context.Context, common.Address) ([]byte, error) {
	return []byte{1}, nil
}
func (r *sendRecorder) PendingNonceAt(context.Context, common.Address) (uint64, error) { return 0, nil }

// errNilContext is what ethclient answers (net/http: nil Context) when a call gets no context.
var errNilContext = errors.New("net/http: nil Context")

func (r *sendRecorder) SuggestGasPrice(ctx context.Context) (*big.Int, error) {
	if ctx == nil {
		return nil, errNilContext
	}
	return big.NewInt(1), nil
}
func (r *sendRecorder) SuggestGasTipCap(ctx context.Context) (*big.Int, error) {
	if ctx == nil {
		return nil, errNilContext
	}
	return big.NewInt(1), nil
}

// a header without a base fee: London is not on
func (r *sendRecorder) HeaderByNumber(ctx context.Context, _ *big.Int) (*types.Header, error) {
	if ctx == nil {
		return nil, errNilContext
	}
	return &types.Header{}, nil
}
func (r *sendRecorder) EstimateGas(context.Context, ethereum.CallMsg) (uint64, error) {
	return 21000, nil
}
func (r *sendRecorder) SendTransaction(_ context.Context, tx *types.Transaction, _ bind.PrivateTxArgs) error {
	r.sent = tx
	return nil
}
func (r *sendRecorder) PreparePrivateTransaction(data []byte, _ string) ([]byte, error) {
	return data, nil
}

// withChainID is a backend which knows its chain, as ethclient.Client does.
type withChainID struct {
	sendRecorder
	id  *big.Int
	err error
}

func (w *withChainID) ChainID(context.Context) (*big.Int, error) { return w.id, w.err }

func transactOn(t *testing.T, backend bind.ContractTransactor, private bool) *types.Transaction {
	t.Helper()
	parsed, err := abi.JSON(strings.NewReader(`[{"constant":false,"inputs":[],"name":"poke","outputs":[],"type":"function"}]`))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := crypto.GenerateKey()
	opts := bind.NewKeyedTransactor(key)
	if private {
		opts.PrivateFor = []string{"ROAZBWtSacxXQrOe3FGAqJDyJjFePR5ce4TSIzmJ0Bc="}
	}
	contract := bind.NewBoundContract(common.Address{1}, parsed, nil, backend, nil)
	tx, err := contract.Transact(opts, "poke")
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

// A node refuses over RPC a transaction without replay protection since go-ethereum
// 1.10.0: a bound contract signs with the chain id of a backend which has one.
func TestTransactSignsWithTheChainID(t *testing.T) {
	backend := &withChainID{id: big.NewInt(2017)}
	tx := transactOn(t, backend, false)
	if !tx.Protected() {
		t.Fatal("the transaction is not replay protected")
	}
	if tx.ChainId().Cmp(big.NewInt(2017)) != 0 {
		t.Fatalf("chain id %v, want 2017", tx.ChainId())
	}
}

// A backend which does not know its chain (the simulated one), or which fails to answer,
// gets the signer it always had.
func TestTransactWithoutAChainID(t *testing.T) {
	for name, backend := range map[string]bind.ContractTransactor{
		"no method": &sendRecorder{},
		"an error":  &withChainID{err: errors.New("method not found")},
		"no id":     &withChainID{},
	} {
		if tx := transactOn(t, backend, false); tx.Protected() {
			t.Errorf("%s: the transaction is protected, want the signer of old", name)
		}
	}
}

// A private transaction keeps its signer, whatever the backend knows: V is 37 or 38, which
// go-smilo reads as private, and not the one of the chain id 2017.
func TestPrivateTransactKeepsItsSigner(t *testing.T) {
	backend := &withChainID{id: big.NewInt(2017)}
	tx := transactOn(t, backend, true)
	if !tx.IsPrivate() {
		v, _, _ := tx.RawSignatureValues()
		t.Fatalf("the transaction is not private, V is %v", v)
	}
}

// oldNode is a node of a release before 1.10.4: it has no eth_maxPriorityFeePerGas.
type oldNode struct{ withChainID }

func (oldNode) SuggestGasTipCap(context.Context) (*big.Int, error) {
	return nil, errors.New("the method eth_maxPriorityFeePerGas does not exist/is not available")
}

// With no base fee (London is off in every network of go-smilo) the price comes from the call the
// releases before 1.10.4 made, so a bound contract still works against a node of those.
func TestTransactWithoutLondonAsksTheGasPrice(t *testing.T) {
	node := &oldNode{withChainID{id: big.NewInt(1337)}}
	tx := transactOn(t, node, false)
	if tx.GasPrice().Cmp(big.NewInt(1)) != 0 {
		t.Errorf("gas price %v, want the 1 which SuggestGasPrice answers", tx.GasPrice())
	}
	if tx.Type() != types.LegacyTxType {
		t.Errorf("transaction type %d, want a legacy one", tx.Type())
	}
}

// NewKeyedTransactorWithChainID (go-ethereum has it since 1.9.0 and its 1.10.9 bound contract tests call
// it) signs with the chain id it is given, whatever signer Transact passes in.
func TestKeyedTransactorWithChainID(t *testing.T) {
	key, _ := crypto.GenerateKey()
	if _, err := bind.NewKeyedTransactorWithChainID(key, nil); err != bind.ErrNoChainID {
		t.Fatalf("no chain id: %v", err)
	}
	opts, err := bind.NewKeyedTransactorWithChainID(key, big.NewInt(777))
	if err != nil {
		t.Fatal(err)
	}
	tx := types.NewTransaction(0, common.Address{2}, big.NewInt(1), 21000, big.NewInt(0), nil)
	// the signer which Transact passes is for another chain: it is not used
	signed, err := opts.Signer(types.NewEIP155Signer(big.NewInt(1)), opts.From, tx)
	if err != nil {
		t.Fatal(err)
	}
	if signed.ChainId().Cmp(big.NewInt(777)) != 0 {
		t.Errorf("chain id %v, want 777", signed.ChainId())
	}
	from, err := types.Sender(types.NewEIP155Signer(big.NewInt(777)), signed)
	if err != nil || from != opts.From {
		t.Errorf("sender %v, %v, want %v", from, err, opts.From)
	}
	if _, err := opts.Signer(types.NewEIP155Signer(big.NewInt(1)), common.Address{9}, tx); err == nil {
		t.Error("another account was signed for")
	}
}
