package monadcert

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// fixedNet is newNet with keys made from fixed bytes: the seeds of the fuzz test are signed by the same validators in every run.
func fixedNet(t testing.TB, n int) *net {
	g := &net{certs: map[int]*Certifier{}, bls: map[common.Address]params.BLSKey{}, genesis: common.HexToHash("0x1234")}
	for i := 0; i < n; i++ {
		b := crypto.Keccak256([]byte("fuzz-monadcert"), []byte{byte(i)})
		b[0] &= 0x3f
		k, err := crypto.ToECDSA(b)
		require.NoError(t, err)
		a := crypto.PubkeyToAddress(k.PublicKey)
		s, err := blst.SecretKeyFromBytes(b)
		require.NoError(t, err)
		key, proof := blscert.Prove(big.NewInt(2017), a, s)
		g.keys = append(g.keys, k)
		g.vals = append(g.vals, a)
		g.secrets = append(g.secrets, s)
		g.bls[a] = params.BLSKey{Key: key, Proof: proof}
	}
	return g
}

// FuzzVerifyCertificates decodes bytes as a QC, an NEC and a TC and checks each on a chain with BLS keys and on one with signatures:
// nothing panics, and a certificate of the form of the one chain is never one of the other.
func FuzzVerifyCertificates(f *testing.F) {
	g := fixedNet(f, 4)
	bls := g.chain(f)
	plain := types.MonadChain{Validators: g.vals, Genesis: g.genesis}
	hash := common.HexToHash("0xaa")
	qc := g.qc(f, 7, hash, 0, 1, 2)
	tc := g.tcOf(f, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 6}})
	tc.HighQC = qc
	tip := g.tip(f, 9, 9, qc, g.tcOf(f, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 7}}), nil)
	tip.TC.HighQC = qc
	hi := g.tcOf(f, 10, map[int][2]uint64{0: {9, 7}, 1: {9, 7}, 2: {0, 7}})
	hi.HighTip = tip
	nec := g.nec(f, 9, 6, 0, 1, 2)
	for _, v := range []interface{}{qc, tc, hi, nec, tip} {
		b, err := rlp.EncodeToBytes(v)
		require.NoError(f, err)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var q types.MonadQC
		if rlp.DecodeBytes(data, &q) == nil {
			if bls.VerifyQC(&q) == nil && plain.VerifyQC(&q) == nil && q.View > 0 {
				t.Fatal("a QC which holds on a chain with BLS keys and on one without")
			}
		}
		var n types.MonadNEC
		if rlp.DecodeBytes(data, &n) == nil {
			if bls.VerifyNEC(&n) == nil && plain.VerifyNEC(&n) == nil {
				t.Fatal("an NEC which holds in both forms")
			}
		}
		var c types.MonadTC
		if rlp.DecodeBytes(data, &c) == nil {
			if c.Verify(bls) == nil && c.Verify(plain) == nil {
				t.Fatal("a TC which holds in both forms")
			}
		}
		var p types.MonadTip
		if rlp.DecodeBytes(data, &p) == nil {
			_ = bls.VerifyFreshTip(&p)
			_ = plain.VerifyFreshTip(&p)
		}
	})
}
