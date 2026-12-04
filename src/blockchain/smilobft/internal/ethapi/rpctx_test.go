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
	if rpc := newRPCTransaction(protected, common.Hash{1}, 7, 0, nil, config); rpc.From != addr {
		t.Errorf("protected transaction: from %x, want %x", rpc.From, addr)
	}

	// one signed before EIP-155: it has no chain id
	unprotected, err := types.SignTx(types.NewTransaction(1, to, big.NewInt(1), 21000, big.NewInt(1), nil), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	if rpc := newRPCTransaction(unprotected, common.Hash{1}, 7, 0, nil, config); rpc.From != addr {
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
	if rpc := newRPCTransaction(private, common.Hash{1}, 7, 0, nil, config); rpc.From != addr {
		t.Errorf("private transaction: from %x, want %x", rpc.From, addr)
	}
}
