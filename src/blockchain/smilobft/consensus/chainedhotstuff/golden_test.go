package chainedhotstuff

import (
	"fmt"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The golden vectors of the messages of the engine: what a validator of an older release sends and reads. A change of one
// of them is a change of the protocol: a network of two releases would not agree. The keys and the blocks are fixed and a
// secp256k1 signature of go-ethereum is deterministic (RFC 6979), so the signed messages are fixed too.

func fingerprint(b []byte) string {
	return fmt.Sprintf("len=%d keccak=%s", len(b), crypto.Keccak256Hash(b).Hex())
}

func chainedGoldenVectors(t testing.TB) map[string]string {
	s := newSceneKeys(t, fuzzValidators, fuzzKey)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	qc1 := s.qc(b1, 1, q...)
	b2 := s.block(b1, 2, qc1, nil)
	qc2 := s.qc(b2, 2, q...)
	tc3 := s.tc(3, qc2, map[int]uint64{1: 2, 2: 2, 3: 2})
	b4 := s.block(b2, 4, qc2, tc3)
	vote := func(i int, round uint64, b *types.Block) *voteMsg {
		sig, err := crypto.Sign(types.JolteonVoteHash(round, b.Hash()).Bytes(), s.h.hosts[i].key)
		if err != nil {
			t.Fatal(err)
		}
		return &voteMsg{Round: round, Hash: b.Hash(), Sig: sig}
	}
	out := map[string]string{
		"codes":      fmt.Sprintf("proposal=%d vote=%d timeout=%d getblock=%d block=%d", msgProposal, msgVote, msgTimeout, msgGetBlock, msgBlock),
		"genesis":    s.h.genesis.Hash().Hex(),
		"block-1":    b1.Hash().Hex(),
		"block-2":    b2.Hash().Hex(),
		"block-4-tc": b4.Hash().Hex(),
	}
	wire := func(name string, code uint8, v interface{}) {
		data, err := rlp.EncodeToBytes(v)
		if err != nil {
			t.Fatal(err)
		}
		out["data-"+name] = fingerprint(data)
		out["wire-"+name] = fingerprint(encode(code, v))
	}
	wire("proposal", msgProposal, b1)
	wire("proposal-qc", msgProposal, b2)
	wire("proposal-tc", msgProposal, b4)
	wire("vote", msgVote, vote(1, 1, b1))
	wire("timeout", msgTimeout, s.timeoutOf(1, 3, qc2))
	wire("timeout-genesis", msgTimeout, s.timeoutOf(2, 1, s.qc(s.h.genesis, 0)))
	wire("getblock", msgGetBlock, b2.Hash())
	wire("block", msgBlock, b2)
	// the safety data on disk: a node of a later release reads the record of an earlier one
	wire("safety", 0, &safety{Round: 4, LastVote: 3, LastTimeout: 2, QCHigh: qc2, Proposed: 4, LockRound: 1, LockHash: common.HexToHash("0x10c4"), TC: tc3})
	wire("safety-bare", 0, &safety{Round: 1, QCHigh: s.qc(s.h.genesis, 0)})
	return out
}

// The values pass on the code of v1.17.11.24 and on the code of v1.17.11.38: checked by running this file on both tags.
var chainedGolden = map[string]string{
	"block-1":              "0x76200cd67f77716d3bf01e96776ddb5f57557a23360d34759ea1ce47f5cad651",
	"block-2":              "0x4ff298facebfec7fa5eb524585b21e749dee22afee55489b3ca5be84ada65bdf",
	"block-4-tc":           "0x9cbd16a4c3ba090c236549b99def76a19f09a0625e1b1a29b5afc0d124c08e28",
	"codes":                "proposal=1 vote=2 timeout=3 getblock=4 block=5",
	"data-block":           "len=850 keccak=0xcec4fc379d5c0d3abe18a97a9080cd2c3ca2856858c29e86a32abb42b116546e",
	"data-getblock":        "len=33 keccak=0x98e72089295ac84049a44a9e6c7335720453cd8af272370fd77cfcfb6d39c51a",
	"data-proposal":        "len=645 keccak=0x1e9465dc171fecf71a78891809b4d01c520ae3fa38bfdac7f1d7571b0dc59a6e",
	"data-proposal-qc":     "len=850 keccak=0xcec4fc379d5c0d3abe18a97a9080cd2c3ca2856858c29e86a32abb42b116546e",
	"data-proposal-tc":     "len=1304 keccak=0xdb05de3c89cf299eae2e67abf77b48a7e6551d5d26df1b10f8361a8508333a3e",
	"data-safety":          "len=735 keccak=0xdeece5e83744ae9d4bd6b7a6190ac2e59ceec0591948b3e9b044afbf0f010286",
	"data-safety-bare":     "len=76 keccak=0xd1fb1b9c98afe709f099086b436f78b16a096c54545df81cf33e10066753f310",
	"data-timeout":         "len=311 keccak=0x8470f40925b3dc9cafce20545751d9bb110d3247d3207526880e265d5925ca8b",
	"data-timeout-genesis": "len=107 keccak=0xb1d1807bf907cf173a1665c7f365c3dcb0bfb2b97369b2203d94f4fe176b1d61",
	"data-vote":            "len=103 keccak=0xbd787ebfc89c7ec922284ff06b1cf511e3d3b90b6d57fab761d4736003866928",
	"genesis":              "0x17db99175da6781b2e18e02ef843d715a9db4ae300cc707bfa2f9ed8ac46dcbb",
	"wire-block":           "len=857 keccak=0xa5776697141856a869325ee09f1da11b6a5fb95f59552694b752fa596d93b4d7",
	"wire-getblock":        "len=36 keccak=0x0be50dde3dce4f8844be4c79164fb5377418db7aaaf717767342b83c539bbeaa",
	"wire-proposal":        "len=652 keccak=0x5b974372595be39cb44bee754272d13c14968b49be205d06a1fdfa75b3a30ba6",
	"wire-proposal-qc":     "len=857 keccak=0xb0b5fb58ad9f451d7070c4aceb9a577f76a9f0e490ef15618e84985408a67562",
	"wire-proposal-tc":     "len=1311 keccak=0x8bb7252ac14de9fe32fada499910fbb112e9e24d00aea0170bde10480dfe4a85",
	"wire-safety":          "len=742 keccak=0x8612f0b4b3982a98163cb506260cfcf191a87a1bd73630ae85aaca385f0bc621",
	"wire-safety-bare":     "len=81 keccak=0x087234a7c1aeb711cad629d2a88de741fc4aef639577bbf146ed1b31de1cb011",
	"wire-timeout":         "len=318 keccak=0x689f65d5cbeb7ca3cf835e2f984bc3b0a0bd017a985c8a370fb6425d369ccaa6",
	"wire-timeout-genesis": "len=112 keccak=0x43bc5d3328a426266c31d3eb9f6661daca49cbb379dfdf2ffa93760159e25258",
	"wire-vote":            "len=108 keccak=0xdfcc97b3d324167121c4ebf5a82d6ffb910f8aab4d61cf7f10299c1b726cf8f6",
}

func TestMessagesKeepTheirEncoding(t *testing.T) {
	have := chainedGoldenVectors(t)
	again := chainedGoldenVectors(t)
	var names []string
	for name := range have {
		names = append(names, name)
		if have[name] != again[name] {
			t.Fatalf("%s is not deterministic: %s, %s", name, have[name], again[name])
		}
	}
	sort.Strings(names)
	if len(chainedGolden) == 0 {
		for _, name := range names {
			t.Logf("%q: %q,", name, have[name])
		}
		t.Fatal("no golden vectors yet")
	}
	for _, name := range names {
		if have[name] != chainedGolden[name] {
			t.Errorf("%s changed:\nhave %s\nwant %s", name, have[name], chainedGolden[name])
		}
	}
	if len(have) != len(chainedGolden) {
		t.Errorf("%d vectors, %d golden", len(have), len(chainedGolden))
	}
}
