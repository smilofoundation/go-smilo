package ethapi

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// newRPCTransaction takes the signer of the fork which the block is in (go-ethereum 1.10.10, #23683), and
// keeps the Homestead signer for a private transaction (go-smilo). The sender is right for each kind.
func TestNewRPCTransactionSender(t *testing.T) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	config := params.TestChainConfig
	to := common.Address{0x42}

	// a replay protected transaction, in a block of the chain
	protected, err := types.SignTx(types.NewTransaction(0, to, big.NewInt(1), 21000, big.NewInt(1), nil), types.NewEIP155Signer(config.ChainID), key)
	if err != nil {
		t.Fatal(err)
	}
	if rpc := newRPCTransaction(protected, common.Hash{1}, 7, 0, 0, nil, config); rpc.From != addr {
		t.Errorf("protected transaction: from %x, want %x", rpc.From, addr)
	}

	// one signed before EIP-155: it has no chain id
	unprotected, err := types.SignTx(types.NewTransaction(1, to, big.NewInt(1), 21000, big.NewInt(1), nil), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	if rpc := newRPCTransaction(unprotected, common.Hash{1}, 7, 0, 0, nil, config); rpc.From != addr {
		t.Errorf("unprotected transaction: from %x, want %x", rpc.From, addr)
	}

	// a private one: signed with the Homestead signer, then marked (V is 37 or 38)
	private, err := types.SignTx(types.NewTransaction(2, to, big.NewInt(0), 21000, big.NewInt(0), []byte("payload hash")), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	private.SetPrivate()
	if !private.IsPrivate() {
		t.Fatal("the transaction is not private")
	}
	if rpc := newRPCTransaction(private, common.Hash{1}, 7, 0, 0, nil, config); rpc.From != addr {
		t.Errorf("private transaction: from %x, want %x", rpc.From, addr)
	}
}

// A pending transaction is shown with the signer of the next block (go-ethereum 1.10.11, #23765): the
// sender is right for a protected and for a private one.
func TestNewRPCPendingTransactionSender(t *testing.T) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	config := params.TestChainConfig
	current := &types.Header{Number: big.NewInt(9), Difficulty: big.NewInt(1)}

	protected, err := types.SignTx(types.NewTransaction(0, common.Address{0x42}, big.NewInt(1), 21000, big.NewInt(1), nil), types.NewEIP155Signer(config.ChainID), key)
	if err != nil {
		t.Fatal(err)
	}
	if rpc := NewRPCPendingTransaction(protected, current, config); rpc.From != addr {
		t.Errorf("protected pending transaction: from %x, want %x", rpc.From, addr)
	}
	if rpc := NewRPCPendingTransaction(protected, nil, config); rpc.From != addr {
		t.Errorf("protected pending transaction without a header: from %x, want %x", rpc.From, addr)
	}

	private, err := types.SignTx(types.NewTransaction(1, common.Address{0x42}, big.NewInt(0), 21000, big.NewInt(0), []byte("payload hash")), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	private.SetPrivate()
	if rpc := NewRPCPendingTransaction(private, current, config); rpc.From != addr {
		t.Errorf("private pending transaction: from %x, want %x", rpc.From, addr)
	}
}

// The V of an EIP-155 transaction of chain ID 1 is 37 or 38, the V of a private transaction. Chain ID 1 has no private
// transactions: the sender of the transaction, of the pending one and of the receipt is the key which signed (#297); on
// another chain a private transaction still has the Homestead signer.
func TestTheSenderOfATransactionOfChainOne(t *testing.T) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	config := *params.MergedTestChainConfig
	config.IsSmilo = false
	seen := map[uint64]bool{}
	// until both parities of v are seen (the key is random)
	for nonce := uint64(0); nonce < 64 && (nonce < 4 || len(seen) < 2); nonce++ {
		tx, err := types.SignTx(types.NewTransaction(nonce, common.Address{0x42}, big.NewInt(1), 21000, big.NewInt(1), nil), types.LatestSigner(&config), key)
		if err != nil {
			t.Fatal(err)
		}
		v, _, _ := tx.RawSignatureValues()
		seen[v.Uint64()] = true
		if v.Uint64() != 37 && v.Uint64() != 38 {
			t.Fatalf("v of chain 1 is %v", v)
		}
		if rpc := newRPCTransaction(tx, common.Hash{1}, 7, 0, 0, nil, &config); rpc.From != addr {
			t.Errorf("nonce %d: from %x, want %x", nonce, rpc.From, addr)
		}
		if rpc := NewRPCPendingTransaction(tx, nil, &config); rpc.From != addr {
			t.Errorf("nonce %d, pending: from %x, want %x", nonce, rpc.From, addr)
		}
		if from, err := types.Sender(ReceiptSigner(&config, tx), tx); err != nil || from != addr {
			t.Errorf("nonce %d, receipt: from %x (%v), want %x", nonce, from, err, addr)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("both parities of v were not tried: %v", seen)
	}

	// another chain: a private transaction is signed with the Homestead signer, and the receipt is read with it
	other := params.TestChainConfig
	private, err := types.SignTx(types.NewTransaction(0, common.Address{0x42}, big.NewInt(0), 21000, big.NewInt(0), []byte("payload hash")), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	private.SetPrivate()
	if from, err := types.Sender(ReceiptSigner(other, private), private); err != nil || from != addr {
		t.Errorf("private, receipt: from %x (%v), want %x", from, err, addr)
	}
}
