package jcert

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A certificate which comes over the wire is RLP of any bytes: it decodes or not, it verifies or not, and it never panics
// the verification, in either form. A certificate which verifies in the form of one chain does not in the other.
//
//	go test -run xxx -fuzz FuzzCertificates -fuzztime 60s ./src/blockchain/smilobft/consensus/jcert/
func FuzzCertificates(f *testing.F) {
	g := newNet(f, 4)
	bls, plain := g.certifier(f, 0), g.plain(f)
	hash := common.HexToHash("0xabc")
	qc, err := bls.BuildQC(5, hash, g.votes(f, 5, hash, 0, 1, 2))
	require.NoError(f, err)
	tc, err := bls.BuildTC(9, g.timeouts(f, 9, map[int]uint64{0: 5, 1: 0, 2: 5}), qc)
	require.NoError(f, err)
	for _, v := range []interface{}{qc, tc} {
		enc, err := rlp.EncodeToBytes(v)
		require.NoError(f, err)
		f.Add(enc)
		f.Add(enc[:len(enc)/2])
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var q types.JolteonQC
		if rlp.DecodeBytes(data, &q) == nil {
			a, b := bls.VerifyQC(&q), plain.VerifyQC(&q)
			if a == nil && b == nil {
				t.Fatal("a QC verifies in both forms")
			}
			_ = q.IsGenesis(g.genesis)
			_ = q.HasBLS()
		}
		var c types.JolteonTC
		if rlp.DecodeBytes(data, &c) == nil {
			a, b := bls.VerifyTC(&c), plain.VerifyTC(&c)
			if a == nil && b == nil {
				t.Fatal("a TC verifies in both forms")
			}
			_ = c.MaxHighQCRound()
		}
	})
}
