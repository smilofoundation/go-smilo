package types

import (
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// Fuzz tests of what a node reads from the network and from a block of a peer in the HotStuff family: the extra data of
// the headers and the certificates. A plain `go test` runs the seeds; `go test -fuzz=FuzzJolteonExtra` searches.
// The properties: no panic, and what decodes encodes to something which decodes to the same value.

func hotstuffSeedExtras() [][]byte {
	var seeds [][]byte
	for _, h := range hotstuffGoldenHeaders() {
		seeds = append(seeds, h.Extra)
		for _, cut := range []int{0, 1, BFTExtraVanity, BFTExtraVanity + 1, len(h.Extra) / 2, len(h.Extra) - 1} {
			if cut >= 0 && cut < len(h.Extra) {
				seeds = append(seeds, h.Extra[:cut])
			}
		}
	}
	return seeds
}

func fuzzHeader(digest common.Hash, extra []byte) *Header {
	return &Header{Number: big.NewInt(7), Difficulty: big.NewInt(1), MixDigest: digest, Extra: extra, Coinbase: common.Address{1}, Time: 99}
}

func FuzzJolteonExtra(f *testing.F) {
	for _, seed := range hotstuffSeedExtras() {
		f.Add(seed)
	}
	addrs, _ := goldenSet(4)
	genesis := common.HexToHash("0x67656e65736973")
	f.Fuzz(func(t *testing.T, extra []byte) {
		h := fuzzHeader(ChainedHotStuffDigest, extra)
		e, err := ExtractJolteonExtra(h)
		// the hashes and the signer never panic, whatever the extra data is
		_ = h.Hash()
		_, _ = JolteonSealHash(h)
		_, _ = JolteonSigner(h)
		if err != nil {
			return
		}
		if e.QC != nil {
			_ = e.QC.Verify(addrs)
			_ = e.QC.IsGenesis(genesis)
		}
		if e.TC != nil {
			_ = e.TC.Verify(addrs, genesis)
			_ = e.TC.MaxHighQCRound()
		}
		again := fuzzHeader(ChainedHotStuffDigest, nil)
		if err := SetJolteonExtra(again, e); err != nil {
			t.Fatalf("a decoded extra data does not encode: %v", err)
		}
		back, err := ExtractJolteonExtra(again)
		if err != nil || !reflect.DeepEqual(e, back) {
			t.Fatalf("encode and decode again give another value: %v", err)
		}
	})
}

func FuzzBLSExtra(f *testing.F) {
	for _, seed := range hotstuffSeedExtras() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, extra []byte) {
		h := fuzzHeader(HotStuffBLSDigest, extra)
		e, err := ExtractBLSExtra(h)
		_ = h.Hash()
		_ = h.SealHashWithRound(0)
		_ = h.SealHashWithRound(3)
		_, _ = ReadHeaderValidators(h)
		if err != nil {
			return
		}
		again := fuzzHeader(HotStuffBLSDigest, nil)
		if err := SetBLSExtra(again, e); err != nil {
			t.Fatalf("a decoded extra data does not encode: %v", err)
		}
		back, err := ExtractBLSExtra(again)
		if err != nil || !reflect.DeepEqual(e, back) {
			t.Fatalf("encode and decode again give another value: %v", err)
		}
	})
}

func FuzzHotStuffQBFTExtra(f *testing.F) {
	for _, seed := range hotstuffSeedExtras() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, extra []byte) {
		h := fuzzHeader(HotStuffDigest, extra)
		e, err := ExtractQBFTExtra(h)
		_ = h.Hash()
		_ = h.QBFTHashWithRoundNumber(0)
		_, _ = ReadHeaderValidators(h)
		_, _ = QBFTAddressesOfSeals(h)
		if err != nil {
			return
		}
		again := fuzzHeader(HotStuffDigest, nil)
		if err := SetQBFTExtra(again, e); err != nil {
			t.Fatalf("a decoded extra data does not encode: %v", err)
		}
		back, err := ExtractQBFTExtra(again)
		if err != nil || !reflect.DeepEqual(e, back) {
			t.Fatalf("encode and decode again give another value: %v", err)
		}
	})
}

// A certificate which comes over the wire is RLP: it decodes or it does not, and it never panics the verification.
func FuzzJolteonCertificates(f *testing.F) {
	qc, tc, _, _ := goldenJolteon()
	for _, v := range []interface{}{qc, tc} {
		encoded, err := rlp.EncodeToBytes(v)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(encoded)
		f.Add(encoded[:len(encoded)/2])
	}
	addrs, _ := goldenSet(4)
	genesis := common.HexToHash("0x67656e65736973")
	f.Fuzz(func(t *testing.T, data []byte) {
		var q JolteonQC
		if rlp.DecodeBytes(data, &q) == nil {
			_ = q.Verify(addrs)
			_ = q.IsGenesis(genesis)
		}
		var c JolteonTC
		if rlp.DecodeBytes(data, &c) == nil {
			_ = c.Verify(addrs, genesis)
		}
	})
}

// The signatures of a certificate: a signature of any bytes is refused or recovers an address, and never panics.
func FuzzJolteonRecover(f *testing.F) {
	_, signers := goldenSet(1)
	hash := common.HexToHash("0x01")
	f.Add(hash.Bytes(), signers[0](hash))
	f.Add(hash.Bytes(), make([]byte, 65))
	f.Add(hash.Bytes(), []byte{})
	f.Fuzz(func(t *testing.T, h, sig []byte) {
		_, _ = JolteonRecover(common.BytesToHash(h), sig)
	})
}

// ---------------------------------------------------------------------------------------------------------------------
// Benchmarks of the verification of a certificate: what a node pays for each block of a chained chain (the QC of the parent
// is in the header) and for a TC, with the signatures of the committee as ECDSA ones. A quorum is ceil(2N/3).

type benchSet struct {
	addrs []common.Address
	keys  []*ecdsa.PrivateKey
}

func newBenchSet(n int) *benchSet {
	s := &benchSet{}
	for i := 0; i < n; i++ {
		key, err := crypto.ToECDSA(common.LeftPadBytes(big.NewInt(int64(i+1)).Bytes(), 32))
		if err != nil {
			panic(err)
		}
		s.keys = append(s.keys, key)
		s.addrs = append(s.addrs, crypto.PubkeyToAddress(key.PublicKey))
	}
	return s
}

func (s *benchSet) qc(round uint64, hash common.Hash) *JolteonQC {
	qc := &JolteonQC{Round: round, Hash: hash}
	for _, key := range s.keys[:JolteonQuorum(len(s.keys))] {
		sig, err := crypto.Sign(JolteonVoteHash(round, hash).Bytes(), key)
		if err != nil {
			panic(err)
		}
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

func (s *benchSet) tc(genesis common.Hash, round uint64, high *JolteonQC) *JolteonTC {
	tc := &JolteonTC{Round: round, HighQC: high}
	for _, key := range s.keys[:JolteonQuorum(len(s.keys))] {
		sig, err := crypto.Sign(JolteonTimeoutHash(genesis, round, high.Round).Bytes(), key)
		if err != nil {
			panic(err)
		}
		tc.Entries = append(tc.Entries, JolteonTimeout{HighQCRound: high.Round, Sig: sig})
	}
	return tc
}

func BenchmarkJolteonQCVerify(b *testing.B) {
	for _, n := range []int{4, 100, 1000} {
		b.Run(fmt.Sprintf("validators=%d", n), func(b *testing.B) {
			s := newBenchSet(n)
			qc := s.qc(7, common.HexToHash("0xb10c"))
			if err := qc.Verify(s.addrs); err != nil {
				b.Fatal(err)
			}
			encoded, _ := rlp.EncodeToBytes(qc)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := qc.Verify(s.addrs); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(encoded)), "bytes/qc")
		})
	}
}

func BenchmarkJolteonTCVerify(b *testing.B) {
	genesis := common.HexToHash("0x67656e65736973")
	for _, n := range []int{4, 100, 1000} {
		b.Run(fmt.Sprintf("validators=%d", n), func(b *testing.B) {
			s := newBenchSet(n)
			tc := s.tc(genesis, 8, s.qc(7, common.HexToHash("0xb10c")))
			if err := tc.Verify(s.addrs, genesis); err != nil {
				b.Fatal(err)
			}
			encoded, _ := rlp.EncodeToBytes(tc)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := tc.Verify(s.addrs, genesis); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(encoded)), "bytes/tc")
		})
	}
}
