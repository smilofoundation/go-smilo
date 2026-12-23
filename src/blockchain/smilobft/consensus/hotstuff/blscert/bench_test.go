package blscert

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// What a node pays for the certificate of a block with BLS keys (the committed seals of a header are one aggregate and a
// bitmap): the aggregation of the keys of the signers, and one pairing check. Against the list of ECDSA signatures of
// core/types BenchmarkJolteonQCVerify.

func benchCertificate(b *testing.B, n int) (publics []blst.PublicKey, message, aggregate, bitmap []byte, quorum int) {
	b.Helper()
	addrs, secrets := make([]common.Address, n), make([]blst.SecretKey, n)
	publics = make([]blst.PublicKey, n)
	for i := range secrets {
		var err error
		if secrets[i], err = blst.RandKey(); err != nil {
			b.Fatal(err)
		}
		addrs[i], publics[i] = common.BigToAddress(big.NewInt(int64(i+1))), secrets[i].PublicKey()
	}
	message = Message(Domain(big.NewInt(10), common.Hash{1}), []byte("block"))
	quorum = (2*n + 2) / 3
	signatures := map[common.Address][]byte{}
	for i := 0; i < quorum; i++ {
		signatures[addrs[i]] = secrets[i].Sign(message).Marshal()
	}
	var err error
	if aggregate, bitmap, err = Aggregate(addrs, signatures); err != nil {
		b.Fatal(err)
	}
	return
}

func BenchmarkVerifyAggregate(b *testing.B) {
	for _, n := range []int{4, 100, 1000} {
		b.Run(fmt.Sprintf("validators=%d", n), func(b *testing.B) {
			publics, message, aggregate, bitmap, quorum := benchCertificate(b, n)
			if _, err := VerifyAggregate(publics, message, aggregate, bitmap, quorum); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := VerifyAggregate(publics, message, aggregate, bitmap, quorum); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(aggregate)+len(bitmap)), "bytes/certificate")
		})
	}
}

func BenchmarkAggregate(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprintf("validators=%d", n), func(b *testing.B) {
			addrs, signatures := make([]common.Address, n), map[common.Address][]byte{}
			message := Message(Domain(big.NewInt(10), common.Hash{1}), []byte("block"))
			for i := 0; i < n; i++ {
				secret, err := blst.RandKey()
				if err != nil {
					b.Fatal(err)
				}
				addrs[i] = common.BigToAddress(big.NewInt(int64(i + 1)))
				if i < (2*n+2)/3 {
					signatures[addrs[i]] = secret.Sign(message).Marshal()
				}
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := Aggregate(addrs, signatures); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// A certificate which comes from a peer: any bitmap, any aggregate, any quorum: it is refused, and never panics.
func FuzzVerifyAggregate(f *testing.F) {
	const n = 5
	publics := make([]blst.PublicKey, n)
	secrets := make([]blst.SecretKey, n)
	addrs := make([]common.Address, n)
	for i := range secrets {
		secrets[i], _ = blst.RandKey()
		publics[i], addrs[i] = secrets[i].PublicKey(), common.Address{byte(i + 1)}
	}
	message := Message(Domain(big.NewInt(10), common.Hash{1}), []byte("block"))
	signatures := map[common.Address][]byte{}
	for i := 0; i < 4; i++ {
		signatures[addrs[i]] = secrets[i].Sign(message).Marshal()
	}
	aggregate, bitmap, err := Aggregate(addrs, signatures)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(aggregate, bitmap, 4)
	f.Add(aggregate, []byte{0xff}, 4)
	f.Add(aggregate[:10], bitmap, 0)
	f.Add([]byte{}, []byte{}, -1)
	f.Fuzz(func(t *testing.T, aggregate, bitmap []byte, quorum int) {
		signers, err := VerifyAggregate(publics, message, aggregate, bitmap, quorum)
		if err != nil {
			return
		}
		if len(signers) == 0 || len(signers) < quorum {
			t.Fatalf("accepted %v for a quorum of %d", signers, quorum)
		}
		for _, s := range signers {
			if s < 0 || s >= n {
				t.Fatalf("signer %d of %d", s, n)
			}
		}
	})
}

func FuzzSigners(f *testing.F) {
	f.Add(5, []byte{0x1f})
	f.Add(9, []byte{0xff, 0x01})
	f.Add(0, []byte{})
	f.Fuzz(func(t *testing.T, size int, bitmap []byte) {
		if size < 0 || size > 1<<16 {
			return
		}
		signers, err := Signers(size, bitmap)
		if err != nil {
			return
		}
		for i, s := range signers {
			if s < 0 || s >= size || i > 0 && s <= signers[i-1] {
				t.Fatalf("signers %v of %d", signers, size)
			}
		}
	})
}
