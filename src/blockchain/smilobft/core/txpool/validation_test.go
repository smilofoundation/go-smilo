package txpool

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// TestBlobCountLimit checks the limit of blobs per transaction of the validation (go-ethereum 1.16.0):
// it is the first check after the type, before anything is verified.
func TestBlobCountLimit(t *testing.T) {
	var (
		head = &types.Header{Number: big.NewInt(1), Time: 1}
		opts = &ValidationOptions{
			Config:       params.TestChainConfig,
			Accept:       1 << types.BlobTxType,
			MaxSize:      1024 * 1024,
			MaxBlobCount: 7,
			MinTip:       big.NewInt(0),
		}
	)
	blobTx := func(n int) *types.Transaction {
		return types.NewTx(&types.BlobTx{
			ChainID:    uint256.NewInt(1),
			Gas:        21000,
			GasTipCap:  uint256.NewInt(1),
			GasFeeCap:  uint256.NewInt(1),
			BlobFeeCap: uint256.NewInt(1),
			BlobHashes: make([]common.Hash, n),
		})
	}
	err := ValidateTransaction(blobTx(8), head, types.LatestSigner(params.TestChainConfig), opts)
	if !errors.Is(err, ErrTxBlobLimitExceeded) {
		t.Fatalf("a transaction with 8 blobs: have %v, want %v", err, ErrTxBlobLimitExceeded)
	}
	// 7 blobs pass the limit (they fail a later check, as the transaction is not signed)
	err = ValidateTransaction(blobTx(7), head, types.LatestSigner(params.TestChainConfig), opts)
	if errors.Is(err, ErrTxBlobLimitExceeded) {
		t.Fatalf("a transaction with 7 blobs is over the limit: %v", err)
	}
}

// TestValidateTransactionEIP2681 checks the nonce limit of EIP-2681 (go-ethereum 1.16.4).
func TestValidateTransactionEIP2681(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var (
		head = &types.Header{
			Number:     big.NewInt(1),
			GasLimit:   5000000,
			Time:       1,
			Difficulty: big.NewInt(1),
		}
		signer = types.LatestSigner(params.TestChainConfig)
		opts   = &ValidationOptions{
			Config:       params.TestChainConfig,
			Accept:       0xFF,
			MaxSize:      32 * 1024,
			MaxBlobCount: 6,
			MinTip:       big.NewInt(0),
		}
		to = common.HexToAddress("0x0000000000000000000000000000000000000001")
	)
	tests := []struct {
		name    string
		nonce   uint64
		wantErr error
	}{
		{"normal nonce", 42, nil},
		{"max allowed nonce (2^64-2)", math.MaxUint64 - 1, nil},
		{"EIP-2681 nonce overflow (2^64-1)", math.MaxUint64, core.ErrNonceMax},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx, _ := types.SignTx(types.NewTx(&types.LegacyTx{
				Nonce: tt.nonce, To: &to, Value: big.NewInt(1000), Gas: 21000, GasPrice: big.NewInt(1),
			}), types.HomesteadSigner{}, key)
			err := ValidateTransaction(tx, head, signer, opts)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateTransaction() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// A blob transaction to the reserved account of a stage B chain is refused (the blob pool does not run the rule of the anonymous operations);
// the same transaction on another chain, or to another account, is not refused for that.
func TestBlobToTheReservedAccountOfAStageBChain(t *testing.T) {
	cfg := *params.TestChainConfig
	head := &types.Header{Number: big.NewInt(1), GasLimit: 10_000_000, Time: 1}
	opts := func(c *params.ChainConfig) *ValidationOptions {
		return &ValidationOptions{Config: c, Accept: 1 << types.BlobTxType, MaxSize: 1024 * 1024, MaxBlobCount: 7, MinTip: big.NewInt(0)}
	}
	to := params.ZBFTStakingAddress
	other := common.Address{9}
	blobTx := func(to common.Address) *types.Transaction {
		return types.NewTx(&types.BlobTx{ChainID: uint256.NewInt(1), Gas: 21000, To: to, GasTipCap: uint256.NewInt(1), GasFeeCap: uint256.NewInt(1),
			BlobFeeCap: uint256.NewInt(1), BlobHashes: make([]common.Hash, 1), Data: []byte{0x11}})
	}
	signer := types.LatestSigner(params.TestChainConfig)
	cfg.ZBFT = &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}
	if err := ValidateTransaction(blobTx(to), head, signer, opts(&cfg)); !errors.Is(err, ErrBlobToStaking) {
		t.Fatalf("a blob to the reserved account of a stage B chain: have %v", err)
	}
	if err := ValidateTransaction(blobTx(other), head, signer, opts(&cfg)); errors.Is(err, ErrBlobToStaking) {
		t.Fatalf("a blob to another account: %v", err)
	}
	if err := ValidateTransaction(blobTx(to), head, signer, opts(params.TestChainConfig)); errors.Is(err, ErrBlobToStaking) {
		t.Fatalf("a blob on a chain which is not stage B: %v", err)
	}
	cfg.ZBFT = &params.ZBFTConfig{}
	if err := ValidateTransaction(blobTx(to), head, signer, opts(&cfg)); errors.Is(err, ErrBlobToStaking) {
		t.Fatalf("a blob on a stage A chain: %v", err)
	}
}
