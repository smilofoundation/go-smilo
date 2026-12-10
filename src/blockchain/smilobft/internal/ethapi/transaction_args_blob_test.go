package ethapi

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
)

// TestSetBlobTxSidecar tests the validation and the filling in of the blobs of eth_fillTransaction (go-ethereum 1.13.12).
func TestSetBlobTxSidecar(t *testing.T) {
	var (
		to                     = common.Address{0x01}
		emptyBlob              = kzg4844.Blob{}
		emptyBlobCommit, _     = kzg4844.BlobToCommitment(&emptyBlob)
		emptyBlobProof, _      = kzg4844.ComputeBlobProof(&emptyBlob, emptyBlobCommit)
		emptyBlobHash          = common.Hash(kzg4844.CalcBlobHashV1(sha256.New(), &emptyBlobCommit))
		value                  = (*hexutil.Big)(common.Big1)
		wantSidecar            = &types.BlobTxSidecar{Blobs: []kzg4844.Blob{emptyBlob}, Commitments: []kzg4844.Commitment{emptyBlobCommit}, Proofs: []kzg4844.Proof{emptyBlobProof}}
		wantHashes             = []common.Hash{emptyBlobHash}
		noBlobsAllowed, errMsg = TransactionArgs{To: &to, Value: value, Blobs: []kzg4844.Blob{emptyBlob}}, `"blobs" is not supported for this RPC method`
	)
	if err := noBlobsAllowed.setBlobTxSidecar(context.Background(), nil); err == nil || err.Error() != errMsg {
		t.Fatalf("blobs in a method which does not allow them: have %v, want %s", err, errMsg)
	}
	tests := []struct {
		name string
		args TransactionArgs
		err  string
	}{
		{"proofs without commitments", TransactionArgs{Blobs: []kzg4844.Blob{{}}, Proofs: []kzg4844.Proof{{}}}, `blob proofs provided while commitments were not`},
		{"commitments without proofs", TransactionArgs{Blobs: []kzg4844.Blob{{}}, Commitments: []kzg4844.Commitment{{}}}, `blob commitments provided while proofs were not`},
		{"commitment count", TransactionArgs{Blobs: []kzg4844.Blob{{}}, Commitments: []kzg4844.Commitment{{}, {}}, Proofs: []kzg4844.Proof{{}, {}}}, `number of blobs and commitments mismatch (have=2, want=1)`},
		{"proof count", TransactionArgs{Blobs: []kzg4844.Blob{{}, {}}, Commitments: []kzg4844.Commitment{{}, {}}, Proofs: []kzg4844.Proof{{}}}, `number of blobs and proofs mismatch (have=1, want=2)`},
		{"bad proofs", TransactionArgs{Blobs: []kzg4844.Blob{{}, {}}, Commitments: []kzg4844.Commitment{{}, {}}, Proofs: []kzg4844.Proof{{}, {}}}, `failed to verify blob proof: short buffer`},
		{"bad hash", TransactionArgs{BlobHashes: []common.Hash{{0x01, 0x22}}, Blobs: []kzg4844.Blob{emptyBlob}, Commitments: []kzg4844.Commitment{emptyBlobCommit}, Proofs: []kzg4844.Proof{emptyBlobProof}}, "blob hash verification failed (have=" + (common.Hash{0x01, 0x22}).String() + ", want=" + emptyBlobHash.String() + ")"},
	}
	for _, tc := range tests {
		args := tc.args
		args.blobSidecarAllowed = true
		if err := args.setBlobTxSidecar(context.Background(), nil); err == nil || err.Error() != tc.err {
			t.Errorf("%s: have error %v, want %s", tc.name, err, tc.err)
		}
	}
	// the commitments, the proofs and the hashes are generated or checked
	for _, args := range []TransactionArgs{
		{Blobs: []kzg4844.Blob{emptyBlob}},
		{Blobs: []kzg4844.Blob{emptyBlob}, BlobHashes: wantHashes, Commitments: wantSidecar.Commitments, Proofs: wantSidecar.Proofs},
	} {
		args.blobSidecarAllowed = true
		if err := args.setBlobTxSidecar(context.Background(), nil); err != nil {
			t.Fatalf("valid blobs: %v", err)
		}
		if len(args.BlobHashes) != 1 || args.BlobHashes[0] != emptyBlobHash {
			t.Errorf("blob hashes: have %v, want %v", args.BlobHashes, wantHashes)
		}
		if len(args.Commitments) != 1 || args.Commitments[0] != emptyBlobCommit || len(args.Proofs) != 1 || args.Proofs[0] != emptyBlobProof {
			t.Errorf("commitments or proofs not as expected")
		}
	}
}

// go-ethereum 1.17.9: eth_call, eth_estimateGas refuse maxFeePerBlobGas without blob hashes (an empty list counts
// as none); eth_simulateV1, the tracers and the fill methods do not run this check.
func TestCheckBlobFeeCap(t *testing.T) {
	zero := new(hexutil.Big)
	for name, test := range map[string]struct {
		args    TransactionArgs
		wantErr bool
	}{
		"no cap":                {TransactionArgs{}, false},
		"cap without hashes":    {TransactionArgs{BlobFeeCap: zero}, true},
		"cap with empty hashes": {TransactionArgs{BlobFeeCap: zero, BlobHashes: []common.Hash{}}, true},
		"cap with hashes":       {TransactionArgs{BlobFeeCap: zero, BlobHashes: []common.Hash{{0x01}}}, false},
		"hashes without a cap":  {TransactionArgs{BlobHashes: []common.Hash{{0x01}}}, false},
	} {
		if err := test.args.checkBlobFeeCap(); (err != nil) != test.wantErr {
			t.Errorf("%s: error %v, want error %v", name, err, test.wantErr)
		}
	}
}
