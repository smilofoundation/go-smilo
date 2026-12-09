package txpool

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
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
