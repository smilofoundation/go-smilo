package core

import (
	"fmt"
	"math/big"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// The golden vectors of the messages of the engine: what a validator of an older release sends and reads. A change of one
// of them is a change of the protocol: a network of two releases would not agree. The keys and the blocks are fixed and a
// secp256k1 signature of go-ethereum is deterministic (RFC 6979), so the signed payloads are fixed too.

func fingerprint(b []byte) string {
	return fmt.Sprintf("len=%d keccak=%s", len(b), crypto.Keccak256Hash(b).Hex())
}

func hotstuffGoldenVectors(t testing.TB) map[string]string {
	f := newFixtureKeys(t, fuzzValidators, 0, fuzzKey)
	leader := f.leader()
	b := f.block(leader, 1)
	justify := f.qc(phasePrepare, 0, b, 0, 1, 2)
	blsLike := &qc{Phase: phaseCommit, View: view(1, 3), Digest: b.Hash(), Sigs: [][]byte{make([]byte, 96)}, Signers: []byte{0x07}}
	blockRLP, err := rlp.EncodeToBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{
		"block-hash":      b.Hash().Hex(),
		"vote-data":       fingerprint(voteData(phasePrepare, view(1, 3), b.Hash())),
		"vote-data-2":     fingerprint(voteData(phasePreCommit, view(1, 3), b.Hash())),
		"seal-data":       fingerprint(mustSealData(t, b, 3)),
		"qc":              fingerprint(f.body(justify)),
		"qc-with-signers": fingerprint(f.body(blsLike)),
		"codes":           fmt.Sprintf("propose=%d vote=%d qc=%d newview=%d timeout=%d", msgPropose, msgVote, msgQC, msgNewView, msgTimeout),
		"phases":          fmt.Sprintf("prepare=%d precommit=%d commit=%d", phasePrepare, phasePreCommit, phaseCommit),
	}
	wire := func(name string, m fuzzMsg) {
		out["body-"+name] = fingerprint(m.Body)
		out["wire-"+name] = fingerprint(f.wire(m))
	}
	wire("propose", fuzzMsg{Code: msgPropose, From: uint8(leader), Body: f.body(&proposeMsg{View: view(1, 0), Proposal: b})})
	wire("propose-justified", fuzzMsg{Code: msgPropose, From: uint8(leader), Body: f.body(&proposeMsg{View: view(1, 3), Proposal: b, Justify: []*qc{justify}})})
	wire("vote", fuzzMsg{Code: msgVote, From: 1, Body: f.body(&voteMsg{Phase: phasePrepare, View: view(1, 0), Digest: b.Hash()}), Seal: f.sig(1, phasePrepare, 0, b)})
	wire("vote-commit", fuzzMsg{Code: msgVote, From: 1, Body: f.body(&voteMsg{Phase: phaseCommit, View: view(1, 0), Digest: b.Hash()}), Seal: f.sig(1, phaseCommit, 0, b)})
	wire("qc", fuzzMsg{Code: msgQC, From: uint8(leader), Body: f.body(&qcMsg{QC: justify})})
	wire("newview", fuzzMsg{Code: msgNewView, From: 2, Body: f.body(&newViewMsg{View: view(1, 1), HighQC: []*qc{justify}, Block: blockRLP})})
	wire("newview-empty", fuzzMsg{Code: msgNewView, From: 2, Body: f.body(&newViewMsg{View: view(1, 1)})})
	wire("timeout", fuzzMsg{Code: msgTimeout, From: 3, Body: f.body(&timeoutMsg{View: view(1, 5)})})
	return out
}

func mustSealData(t testing.TB, proposal istanbul.Proposal, round int64) []byte {
	t.Helper()
	data, err := sealData(proposal, big.NewInt(round))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The values pass on the code of v1.17.11.24 and on the code of v1.17.11.38: checked by running this file on both tags.
var hotstuffGolden = map[string]string{
	"block-hash":             "0xc660a303f9f022ba735cc4856d3ac60bc86244c4b9e7c6c2a0736870f90fbf16",
	"body-newview":           "len=791 keccak=0xa89db961c886ede351cfab9a7da55916885c462324e78b5a731a7e9ab179c403",
	"body-newview-empty":     "len=6 keccak=0xbcc880e5cde6fc49205cfba18fe48e483a0cfd20f5e92d5e3649ec1ea1c8628e",
	"body-propose":           "len=545 keccak=0x95f7e0dd202aa46d49060f92c0cb644d6960714c2f24367a7780818236b3753a",
	"body-propose-justified": "len=788 keccak=0xe53c53b8b87968ad8353f7c0c18bc191ae752450073e5a444c05b693a9a55fd9",
	"body-qc":                "len=244 keccak=0xa62d587c719ee3e84bb1574035ff8b6a2026b66be91ba76fbe0b9dcfb589f29d",
	"body-timeout":           "len=4 keccak=0xa5e03d4fdf94648b8adc7511440cffa3f8cbf922751c925098ea140490872229",
	"body-vote":              "len=38 keccak=0x9404ff79a0c19009774b89f6ec411bab647d10198f7125eacc8deb99e2a0527c",
	"body-vote-commit":       "len=38 keccak=0x1137f322c429273403df9c78f92a327ccd59b649f216046cf1806574fc27b71d",
	"codes":                  "propose=0 vote=1 qc=2 newview=3 timeout=4",
	"phases":                 "prepare=1 precommit=2 commit=3",
	"qc":                     "len=242 keccak=0x0f1e5b367536c668e37a6b8915376faeee66cd0d5bf248611b192318ce753ad9",
	"qc-with-signers":        "len=140 keccak=0x1468946032785e1abcd872a9d34d23f9b3da099ec08e1b1c6ef66cd40480f40f",
	"seal-data":              "len=32 keccak=0x3e9d87d90382c050460af20388a40e5a091e69709158fda7316fa05147526c10",
	"vote-data":              "len=48 keccak=0xe49cac6f7bd7899d7f7fd3a0c1a2552df5669603e5fc6d8dab1232629b7530e5",
	"vote-data-2":            "len=48 keccak=0x7f559048c0e0cbcf9bbd79e8c9a87bb54b95f30680f33f146d3e3289992ce49b",
	"wire-newview":           "len=887 keccak=0x36be2c6c8d59cbe2bea9d2041353ba6693b03bb62b69f9f1b16d7388a19d271b",
	"wire-newview-empty":     "len=99 keccak=0x36f4d9b25c54f93086c6c5056788c9e839d420cf2dfd021396984d71571861a6",
	"wire-propose":           "len=641 keccak=0x36b19e08cfeff7889755dca21d014362725b8c6e62bd9be031352974579eb3ed",
	"wire-propose-justified": "len=884 keccak=0x90146905eb413fb688aea00bf81b3ea1d56c7043632bc36b01bbb77a280b06b2",
	"wire-qc":                "len=339 keccak=0xd3c4223c021bfbaa2d9819e71c4d2a25bd611b030570bb1b178141bf4fc2b698",
	"wire-timeout":           "len=97 keccak=0x5c3674f18666ff553407511f32e52368ff6e9367145c5f0d18de44bded09fbab",
	"wire-vote":              "len=197 keccak=0x189deb1f57d169537d94a612438459b5587121ed313e883318ed30d0b912418d",
	"wire-vote-commit":       "len=197 keccak=0x89090cc7cf761d179359f1b61f476868836a0bef66a4cfd4616c1aef044671dd",
}

func TestMessagesKeepTheirEncoding(t *testing.T) {
	have := hotstuffGoldenVectors(t)
	again := hotstuffGoldenVectors(t)
	var names []string
	for name := range have {
		names = append(names, name)
		if have[name] != again[name] {
			t.Fatalf("%s is not deterministic: %s, %s", name, have[name], again[name])
		}
	}
	sort.Strings(names)
	if len(hotstuffGolden) == 0 {
		for _, name := range names {
			t.Logf("%q: %q,", name, have[name])
		}
		t.Fatal("no golden vectors yet")
	}
	for _, name := range names {
		if have[name] != hotstuffGolden[name] {
			t.Errorf("%s changed:\nhave %s\nwant %s", name, have[name], hotstuffGolden[name])
		}
	}
	if len(have) != len(hotstuffGolden) {
		t.Errorf("%d vectors, %d golden", len(have), len(hotstuffGolden))
	}
}
