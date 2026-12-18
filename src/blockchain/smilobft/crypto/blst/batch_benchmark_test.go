package blst

import (
	"fmt"
	"testing"
)

// The cost of the check of one batch of votes for one value (what the aggregator of ZBFT does for a round: backend/aggregator.go): n signatures
// over the same 32 bytes, each from its own key, in one FastAggregateVerifyBatch (n + 1 pairings in one multi pairing, the random scalars). The
// sizes are those of committees of the measurements and over them (the default limit of a committee is 100).
func BenchmarkFastAggregateVerifyBatch(b *testing.B) {
	for _, n := range []int{4, 25, 50, 100, 200} {
		b.Run(fmt.Sprintf("votes-%d", n), func(b *testing.B) {
			msg := [32]byte{1, 2, 3}
			sigs := make([]Signature, n)
			keys := make([]PublicKey, n)
			for i := 0; i < n; i++ {
				sk, err := RandKey()
				if err != nil {
					b.Fatal(err)
				}
				sigs[i] = sk.Sign(msg[:])
				keys[i] = sk.PublicKey()
			}
			if !FastAggregateVerifyBatch(sigs, keys, msg) {
				b.Fatal("the batch is not valid")
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if !FastAggregateVerifyBatch(sigs, keys, msg) {
					b.Fatal("the batch is not valid")
				}
			}
		})
	}
}

// A batch with one bad signature is found out by the check (the aggregator then looks for the bad one).
func TestFastAggregateVerifyBatchRefusesOneBadSignature(t *testing.T) {
	msg := [32]byte{9}
	other := [32]byte{8}
	sigs := make([]Signature, 10)
	keys := make([]PublicKey, 10)
	for i := range sigs {
		sk, err := RandKey()
		if err != nil {
			t.Fatal(err)
		}
		sigs[i], keys[i] = sk.Sign(msg[:]), sk.PublicKey()
	}
	if !FastAggregateVerifyBatch(sigs, keys, msg) {
		t.Fatal("the good batch is refused")
	}
	sk, _ := RandKey()
	sigs[3] = sk.Sign(other[:])
	if FastAggregateVerifyBatch(sigs, keys, msg) {
		t.Fatal("a batch with a signature over another message is accepted")
	}
}
