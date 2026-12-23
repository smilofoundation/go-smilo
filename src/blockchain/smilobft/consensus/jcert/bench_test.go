package jcert

import (
	"crypto/ecdsa"
	"fmt"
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

// The numbers of the documents: the size of a QC and a TC, the time to check them, and the time to check one vote, with
// signatures (ECDSA) and with BLS, at 4, 100 and 1000 validators.
// go test -run xxx -bench . ./src/blockchain/smilobft/consensus/jcert/

// benchNet makes n validators with BLS keys; the ECDSA signers are made for the form with signatures.
func benchNet(b *testing.B, n int) (*net, []*ecdsaSigner) {
	g := &net{bls: map[common.Address]params.BLSKey{}, genesis: common.HexToHash("0x1234")}
	var signers []*ecdsaSigner
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		require.NoError(b, err)
		a := crypto.PubkeyToAddress(k.PublicKey)
		s, err := blst.RandKey()
		require.NoError(b, err)
		key, proof := blscert.Prove(chainID, a, s)
		g.vals = append(g.vals, a)
		g.secrets = append(g.secrets, s)
		g.bls[a] = params.BLSKey{Key: key, Proof: proof}
		signers = append(signers, &ecdsaSigner{k})
	}
	return g, signers
}

type ecdsaSigner struct{ key interface{} }

type ecdsaKeyPair struct{ k *ecdsa.PrivateKey }

func BenchmarkQC(b *testing.B) {
	for _, n := range []int{4, 100, 1000} {
		g, _ := benchNet(b, n)
		q := types.JolteonQuorum(n)
		hash := common.HexToHash("0xabc")
		// the BLS form
		c, err := New(g.vals, g.genesis, "bench", chainID, g.bls, common.Address{}, nil)
		require.NoError(b, err)
		votes := map[common.Address][]byte{}
		for i := 0; i < q; i++ {
			votes[g.vals[i]] = g.secrets[i].Sign(c.voteMessage(5, hash)).Marshal()
		}
		qc, err := c.BuildQC(5, hash, votes)
		require.NoError(b, err)
		enc, _ := rlp.EncodeToBytes(qc)
		b.Run(fmt.Sprintf("bls/%d/verify (%d bytes)", n, len(enc)), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if err := c.VerifyQC(qc); err != nil {
					b.Fatal(err)
				}
			}
		})
		// one vote at the leader
		sig := g.secrets[0].Sign(c.voteMessage(5, hash)).Marshal()
		b.Run(fmt.Sprintf("bls/%d/one vote", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := c.VoteSigner(5, hash, sig, g.vals[0]); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkQCSignatures is the same QC in the form with signatures, for the comparison.
func BenchmarkQCSignatures(b *testing.B) {
	for _, n := range []int{4, 100, 1000} {
		var vals []common.Address
		var keys []*ecdsaKeyPair
		for i := 0; i < n; i++ {
			k, err := crypto.GenerateKey()
			require.NoError(b, err)
			keys = append(keys, &ecdsaKeyPair{k})
			vals = append(vals, crypto.PubkeyToAddress(k.PublicKey))
		}
		hash := common.HexToHash("0xabc")
		qc := &types.JolteonQC{Round: 5, Hash: hash}
		for i := 0; i < types.JolteonQuorum(n); i++ {
			sig, err := crypto.Sign(types.JolteonVoteHash(5, hash).Bytes(), keys[i].k)
			require.NoError(b, err)
			qc.Sigs = append(qc.Sigs, sig)
		}
		enc, _ := rlp.EncodeToBytes(qc)
		c, err := New(vals, common.HexToHash("0x1234"), "bench", nil, nil, common.Address{}, nil)
		require.NoError(b, err)
		b.Run(fmt.Sprintf("ecdsa/%d/verify (%d bytes)", n, len(enc)), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if err := c.VerifyQC(qc); err != nil {
					b.Fatal(err)
				}
			}
		})
		sig := qc.Sigs[0]
		b.Run(fmt.Sprintf("ecdsa/%d/one vote", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := c.VoteSigner(5, hash, sig, common.Address{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkTC is a TC of a quorum with two groups (the usual worst case of a round: some validators saw one more QC).
func BenchmarkTC(b *testing.B) {
	for _, n := range []int{4, 100, 1000} {
		g, _ := benchNet(b, n)
		q := types.JolteonQuorum(n)
		c, err := New(g.vals, g.genesis, "bench", chainID, g.bls, common.Address{}, nil)
		require.NoError(b, err)
		hash := common.HexToHash("0xabc")
		votes := map[common.Address][]byte{}
		for i := 0; i < q; i++ {
			votes[g.vals[i]] = g.secrets[i].Sign(c.voteMessage(3, hash)).Marshal()
		}
		high, err := c.BuildQC(3, hash, votes)
		require.NoError(b, err)
		var timeouts []Timeout
		for i := 0; i < q; i++ {
			r := uint64(0)
			if i%2 == 0 {
				r = 3
			}
			timeouts = append(timeouts, Timeout{Signer: g.vals[i], HighQCRound: r, Sig: g.secrets[i].Sign(c.timeoutMessage(9, r)).Marshal()})
		}
		tc, err := c.BuildTC(9, timeouts, high)
		require.NoError(b, err)
		enc, _ := rlp.EncodeToBytes(tc)
		b.Run(fmt.Sprintf("bls/%d/verify (%d bytes)", n, len(enc)), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if err := c.VerifyTC(tc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
