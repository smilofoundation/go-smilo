package message

import (
	"fmt"
	"testing"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// BenchmarkQuorumCertificate measures what a node does for the votes of one round with a committee of n members (the cost which the size
// of the committee gives): the aggregation of the 2/3 + 1 signatures of one vote and its check against the aggregated public key. The
// numbers are in docs/zbft.md ("What was measured").
func BenchmarkQuorumCertificate(b *testing.B) {
	for _, n := range []int{4, 20, 100, 300, 1000} {
		q := 2*n/3 + 1
		var msg [32]byte
		msg[0] = 7
		pubs := make([]blst.PublicKey, q)
		sigs := make([]blst.Signature, q)
		for i := 0; i < q; i++ {
			sk, err := blst.RandKey()
			if err != nil {
				b.Fatal(err)
			}
			pubs[i] = sk.PublicKey()
			sigs[i] = sk.Sign(msg[:])
		}
		b.Run(fmt.Sprintf("aggregate/n=%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = blst.AggregateSignatures(sigs)
			}
		})
		agg := blst.AggregateSignatures(sigs)
		b.Run(fmt.Sprintf("verify/n=%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				pub, err := blst.AggregatePublicKeys(pubs)
				if err != nil {
					b.Fatal(err)
				}
				if !agg.Verify(pub, msg[:], false) {
					b.Fatal("the aggregate does not verify")
				}
			}
		})
		b.Run(fmt.Sprintf("verify-one-vote/n=%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if !sigs[0].Verify(pubs[0], msg[:], false) {
					b.Fatal("the signature does not verify")
				}
			}
		})
	}
}
