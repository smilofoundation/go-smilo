package types

import (
	"bytes"
	"fmt"
	"math/big"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// The golden vectors of the HotStuff family (hotstuff, chainedhotstuff): the encoding and the hash of what a node of an
// older release reads and writes. A change of one of them is a change of the chain: it needs a fork gate, and the vector
// is changed only with it. The keys are fixed, and a secp256k1 signature of go-ethereum is deterministic (RFC 6979), so the
// signatures are fixed too.

func goldenSet(n int) (addrs []common.Address, signers []func(common.Hash) []byte) {
	for i := 0; i < n; i++ {
		key, err := crypto.ToECDSA(common.LeftPadBytes([]byte{byte(i + 1)}, 32))
		if err != nil {
			panic(err)
		}
		addrs = append(addrs, crypto.PubkeyToAddress(key.PublicKey))
		signers = append(signers, func(h common.Hash) []byte {
			sig, err := crypto.Sign(h.Bytes(), key)
			if err != nil {
				panic(err)
			}
			return sig
		})
	}
	return addrs, signers
}

func rlpFingerprint(v interface{}) string {
	encoded, err := rlp.EncodeToBytes(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("len=%d keccak=%s", len(encoded), crypto.Keccak256Hash(encoded).Hex())
}

func goldenJolteon() (*JolteonQC, *JolteonTC, *JolteonExtra, common.Hash) {
	_, signers := goldenSet(4)
	genesis := common.HexToHash("0x67656e65736973")
	block := common.HexToHash("0xb10c")
	qc := &JolteonQC{Round: 7, Hash: block}
	for _, sign := range signers[:3] {
		qc.Sigs = append(qc.Sigs, sign(JolteonVoteHash(7, block)))
	}
	tc := &JolteonTC{Round: 8, HighQC: qc}
	for _, sign := range signers[1:] {
		tc.Entries = append(tc.Entries, JolteonTimeout{HighQCRound: 7, Sig: sign(JolteonTimeoutHash(genesis, 8, 7))})
	}
	extra := &JolteonExtra{Round: 9, QC: qc, TC: tc, Seal: bytes.Repeat([]byte{5}, 65)}
	return qc, tc, extra, genesis
}

func hotstuffGoldenHeaders() map[string]*Header {
	base := func(digest common.Hash) *Header {
		return &Header{
			ParentHash:  common.HexToHash("0x01"),
			UncleHash:   EmptyUncleHash,
			Coinbase:    common.HexToAddress("0xcc"),
			Root:        common.HexToHash("0x02"),
			TxHash:      EmptyRootHash,
			ReceiptHash: EmptyRootHash,
			Difficulty:  big.NewInt(1),
			Number:      big.NewInt(7),
			GasLimit:    30000000,
			GasUsed:     21000,
			Time:        1000,
			MixDigest:   digest,
			Nonce:       EncodeNonce(9),
			BaseFee:     big.NewInt(1000),
		}
	}
	addrs, _ := goldenSet(4)
	headers := map[string]*Header{}

	hs := base(HotStuffDigest)
	if err := SetQBFTExtra(hs, &QBFTExtra{Validators: addrs, Round: 3, CommittedSeal: [][]byte{bytes.Repeat([]byte{2}, 65), bytes.Repeat([]byte{3}, 65), bytes.Repeat([]byte{4}, 65)}}); err != nil {
		panic(err)
	}
	headers["hotstuff"] = hs

	bls := base(HotStuffBLSDigest)
	if err := SetBLSExtra(bls, &BLSExtra{Validators: addrs, Keys: [][]byte{bytes.Repeat([]byte{6}, 48), bytes.Repeat([]byte{7}, 48)}, Round: 3,
		Signature: bytes.Repeat([]byte{8}, 96), Signers: []byte{0x0b}}); err != nil {
		panic(err)
	}
	headers["hotstuff-bls"] = bls

	chained := base(ChainedHotStuffDigest)
	_, _, extra, _ := goldenJolteon()
	if err := SetJolteonExtra(chained, extra); err != nil {
		panic(err)
	}
	headers["chainedhotstuff"] = chained
	return headers
}

func hotstuffGoldenVectors() map[string]string {
	qc, tc, extra, genesis := goldenJolteon()
	out := map[string]string{
		"jolteon-vote-hash":    JolteonVoteHash(7, qc.Hash).Hex(),
		"jolteon-timeout-hash": JolteonTimeoutHash(genesis, 8, 7).Hex(),
		"jolteon-qc":           rlpFingerprint(qc),
		"jolteon-tc":           rlpFingerprint(tc),
		"jolteon-extra":        rlpFingerprint(extra),
	}
	for name, header := range hotstuffGoldenHeaders() {
		encoded, err := rlp.EncodeToBytes(header)
		if err != nil {
			panic(err)
		}
		out["header-"+name] = fmt.Sprintf("rlp=%s hash=%s", crypto.Keccak256Hash(encoded).Hex(), header.Hash().Hex())
	}
	for _, round := range []uint32{0, 3} {
		out[fmt.Sprintf("seal-hash-hotstuff-round-%d", round)] = hotstuffGoldenHeaders()["hotstuff"].SealHashWithRound(round).Hex()
		out[fmt.Sprintf("seal-hash-hotstuff-bls-round-%d", round)] = hotstuffGoldenHeaders()["hotstuff-bls"].SealHashWithRound(round).Hex()
	}
	seal, err := JolteonSealHash(hotstuffGoldenHeaders()["chainedhotstuff"])
	if err != nil {
		panic(err)
	}
	out["jolteon-seal-hash"] = seal.Hex()
	return out
}

// The values pass on the code of v1.17.11.24 (the release of the chained form and the BLS certificates) and on the code of
// v1.17.11.38: checked by running this file on both tags.
var hotstuffGolden = map[string]string{
	"header-chainedhotstuff":         "rlp=0x72835432ee4334ba4b08e4a6906cfefee204d79b510cfcd7e4a0dcee436f863c hash=0x72835432ee4334ba4b08e4a6906cfefee204d79b510cfcd7e4a0dcee436f863c",
	"header-hotstuff":                "rlp=0x23a74d020f698d5a7d50949aade2547e40f3dcc7eb7de867ffccd1d7fc383d7f hash=0x1751b2b357509e344dd13156badf7792e57722872e734daa0fd24f34d9705640",
	"header-hotstuff-bls":            "rlp=0x9b07f89454a580251ef9d54f9cf1234c4b10410d4c30a4d1c2a0137003b221b1 hash=0xda0e5f533fccb656f33938a8387497b715b3273480845bef9442413b45c7a4c3",
	"jolteon-extra":                  "len=765 keccak=0xf06992d21a3eba98e062848c2b740734ef3c5e8df85cde994172195603e314e9",
	"jolteon-qc":                     "len=239 keccak=0x0b047ec293801a6a83c54beaf417002a6ab7a837cfc27517ce940cd4db5eb7b5",
	"jolteon-seal-hash":              "0x964a325f508d1f3be851159f4887212375c157d909c06aa61b96c115a32ab5f8",
	"jolteon-tc":                     "len=455 keccak=0x97939cfb8fbc6069673ca69e556a9289d644ec90329008a3ce7f48e9ee6e2c7b",
	"jolteon-timeout-hash":           "0xa080e6646a83e2a4d6d82ddf4c8d6030ac6d0529a50da64ffade57f10bbd7e9b",
	"jolteon-vote-hash":              "0xc2be48453d9443ee8167cf955f2be3c4749cc4bb39d11b99ddddfd28199eef71",
	"seal-hash-hotstuff-bls-round-0": "0xda0e5f533fccb656f33938a8387497b715b3273480845bef9442413b45c7a4c3",
	"seal-hash-hotstuff-bls-round-3": "0xa013e6f9fde7daae2ee2096e48cee72801a54b8e87580a05280e39fbc38d8636",
	"seal-hash-hotstuff-round-0":     "0x1751b2b357509e344dd13156badf7792e57722872e734daa0fd24f34d9705640",
	"seal-hash-hotstuff-round-3":     "0x644f0ca201115a2b7a52eced3a5b52fa6ef83b07cc4cd4170d3496c4d726752f",
}

func TestHotStuffGoldenVectors(t *testing.T) {
	have := hotstuffGoldenVectors()
	var names []string
	for name := range have {
		names = append(names, name)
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

// The vectors are what the verification accepts: a vector which does not verify pins nothing.
func TestHotStuffGoldenCertificatesVerify(t *testing.T) {
	addrs, _ := goldenSet(4)
	qc, tc, _, genesis := goldenJolteon()
	if err := qc.Verify(addrs); err != nil {
		t.Fatal(err)
	}
	if err := tc.Verify(addrs, genesis); err != nil {
		t.Fatal(err)
	}
}

// The hash of a block does not see the seals of a quorum, and does see the rest: the golden header of each form.
func TestHotStuffGoldenHeaderHashes(t *testing.T) {
	headers := hotstuffGoldenHeaders()
	for _, name := range []string{"hotstuff", "hotstuff-bls"} {
		h := headers[name]
		before := h.Hash()
		other := CopyHeader(h)
		switch name {
		case "hotstuff":
			extra, _ := ExtractQBFTExtra(other)
			extra.CommittedSeal, extra.Round = nil, 0
			_ = SetQBFTExtra(other, extra)
		default:
			extra, _ := ExtractBLSExtra(other)
			extra.Signature, extra.Signers, extra.Round = nil, nil, 0
			_ = SetBLSExtra(other, extra)
		}
		if other.Hash() != before {
			t.Errorf("%s: the hash depends on the seals", name)
		}
		other.Time++
		if other.Hash() == before {
			t.Errorf("%s: the hash does not depend on the time", name)
		}
	}
	// a chained block is hashed with its seal, QC and TC
	h := headers["chainedhotstuff"]
	before := h.Hash()
	extra, _ := ExtractJolteonExtra(h)
	extra.Seal = bytes.Repeat([]byte{6}, 65)
	other := CopyHeader(h)
	_ = SetJolteonExtra(other, extra)
	if other.Hash() == before {
		t.Error("chainedhotstuff: the hash does not depend on the seal")
	}
}
