package types

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Golden vectors of the types of a MonadBFT chain, made on master before the BLS certificates (v1.17.11.47): what votes, timeouts, no-endorsements,
// proposals and seals sign, and the bytes of the QC, the NEC, the TC, a tip with an NEC and a tip with a TC, the extra data and the header. A chain
// without BLS keys has to keep all of them: a change here is a change of what a validator signs, or of the hash of an existing block. They are
// deterministic: the keys are made from fixed bytes and the signatures of go-ethereum are (RFC 6979).

func monadGoldenKeys(t *testing.T) ([]common.Address, []*ecdsa.PrivateKey) {
	t.Helper()
	var addrs []common.Address
	var keys []*ecdsa.PrivateKey
	for i := 1; i <= 4; i++ {
		seed := make([]byte, 32)
		seed[31] = byte(i)
		k, err := crypto.ToECDSA(seed)
		require.NoError(t, err)
		keys = append(keys, k)
		addrs = append(addrs, crypto.PubkeyToAddress(k.PublicKey))
	}
	return addrs, keys
}

type monadGolden struct {
	genesis                       common.Hash
	qc                            *MonadQC
	nec                           *MonadNEC
	tc                            *MonadTC
	tipNEC, tipTC                 *MonadTip
	header                        *Header
	tcWithTip                     *MonadTC
	voteHash, proposalID          common.Hash
	timeoutHash, neHash, sealHash common.Hash
}

func monadGoldenObjects(t *testing.T) *monadGolden {
	t.Helper()
	addrs, keys := monadGoldenKeys(t)
	g := &monadGolden{genesis: common.HexToHash("0x1234")}
	blockHash := common.HexToHash("0xabcdef")
	sign := func(h common.Hash, k *ecdsa.PrivateKey) []byte {
		sig, err := crypto.Sign(h.Bytes(), k)
		require.NoError(t, err)
		return sig
	}
	g.qc = &MonadQC{View: 7, BlockHash: blockHash}
	for _, k := range keys[:3] {
		g.qc.Sigs = append(g.qc.Sigs, sign(MonadVoteHash(7, blockHash), k))
	}
	g.nec = &MonadNEC{View: 9, HighTipQCView: 6}
	for _, k := range keys[:3] {
		g.nec.Sigs = append(g.nec.Sigs, sign(MonadNEHash(g.genesis, 9, 6), k))
	}
	// a TC of view 8 with a high QC: two timeouts with a QC of view 7, one with a tip of view 8 over a QC of view 6 (the tip is lower than the high QC)
	g.tc = &MonadTC{View: 8, HighQC: g.qc}
	for i, k := range keys[:3] {
		tip, qcView := uint64(0), uint64(7)
		if i == 2 {
			tip, qcView = 0, 6
		}
		g.tc.Entries = append(g.tc.Entries, MonadTimeout{TipView: tip, QCView: qcView, Sig: sign(MonadTimeoutHash(g.genesis, 8, tip, qcView), k)})
	}
	mkHeader := func(number int64, view uint64, qc *MonadQC, leader int) *Header {
		h := &Header{Number: big.NewInt(number), ParentHash: qc.BlockHash, MixDigest: MonadDigest, Difficulty: big.NewInt(1), Coinbase: addrs[leader], Time: 1700000000, GasLimit: 30000000,
			Extra: make([]byte, BFTExtraVanity)}
		e := &MonadExtra{BlockView: view, QC: qc}
		require.NoError(t, SetMonadExtra(h, e))
		seal, err := MonadSealHash(h)
		require.NoError(t, err)
		e.Seal = sign(seal, keys[leader])
		require.NoError(t, SetMonadExtra(h, e))
		return h
	}
	g.header = mkHeader(9, 9, g.qc, 1)
	// a tip of view 9 made with an NEC (QC of view 6 as the NEC says) and a tip of view 9 made with a TC with a high QC
	necQC := &MonadQC{View: 6, BlockHash: common.HexToHash("0x66")}
	for _, k := range keys[:3] {
		necQC.Sigs = append(necQC.Sigs, sign(MonadVoteHash(6, necQC.BlockHash), k))
	}
	g.tipNEC = &MonadTip{Header: mkHeader(8, 9, necQC, 1), View: 9, NEC: g.nec}
	g.tipNEC.Sig = sign(g.tipNEC.ProposalID(), keys[1])
	g.tipTC = &MonadTip{Header: mkHeader(9, 9, g.qc, 1), View: 9, TC: &MonadTC{View: 8, HighQC: g.qc, Entries: g.tc.Entries}}
	g.tipTC.Sig = sign(g.tipTC.ProposalID(), keys[1])
	// a TC with a high tip (the tip with an NEC)
	g.tcWithTip = &MonadTC{View: 9, HighTip: g.tipNEC}
	for _, k := range keys[:3] {
		g.tcWithTip.Entries = append(g.tcWithTip.Entries, MonadTimeout{TipView: 9, QCView: 6, Sig: sign(MonadTimeoutHash(g.genesis, 9, 9, 6), k)})
	}
	g.voteHash = MonadVoteHash(7, blockHash)
	g.proposalID = MonadProposalID(blockHash, 7)
	g.timeoutHash = MonadTimeoutHash(g.genesis, 8, 9, 6)
	g.neHash = MonadNEHash(g.genesis, 9, 6)
	seal, err := MonadSealHash(g.header)
	require.NoError(t, err)
	g.sealHash = seal
	return g
}

func TestMonadGoldenVectors(t *testing.T) {
	g := monadGoldenObjects(t)
	enc := func(v interface{}) string {
		b, err := rlp.EncodeToBytes(v)
		require.NoError(t, err)
		return digest(b)
	}
	got := map[string]string{
		"vote": g.voteHash.Hex(), "proposal-id": g.proposalID.Hex(), "timeout": g.timeoutHash.Hex(), "ne": g.neHash.Hex(), "seal": g.sealHash.Hex(),
		"header": g.header.Hash().Hex(), "qc": enc(g.qc), "nec": enc(g.nec), "tc": enc(g.tc), "tip-nec": enc(g.tipNEC), "tip-tc": enc(g.tipTC),
		"tc-high-tip": enc(g.tcWithTip), "extra": digest(g.header.Extra),
	}
	for k, v := range got {
		want, ok := monadGolden_[k]
		if !ok || want == "" {
			t.Logf("GOLDEN %s = %q", k, v)
			continue
		}
		assert.Equal(t, want, v, k)
	}
	for k := range monadGolden_ {
		_, ok := got[k]
		assert.True(t, ok, k)
	}
	require.NotEmpty(t, monadGolden_["header"], "the golden vectors are not filled in")
}

// The certificates of the golden vectors verify against the validators of the vectors.
func TestMonadGoldenCertificatesVerify(t *testing.T) {
	addrs, _ := monadGoldenKeys(t)
	g := monadGoldenObjects(t)
	chain := MonadChain{Validators: addrs, Genesis: g.genesis}
	require.NoError(t, chain.VerifyQC(g.qc))
	require.NoError(t, g.nec.Verify(addrs, g.genesis))
	require.NoError(t, g.tc.Verify(chain))
	require.NoError(t, chain.VerifyFreshTip(g.tipNEC))
	require.NoError(t, chain.VerifyFreshTip(g.tipTC))
	require.NoError(t, chain.VerifyHeaderQC(g.header))
}

var monadGolden_ = map[string]string{
	"extra":       "len=342 keccak=0x5635a4cf23e5ffac91c55aed21c21aa422ea1098edc83d81c172f37af1752228",
	"header":      "0xdbcf7dc5b5838615c345da52757e4dba8c137c6fb1ed1fea1eb936c5ec69fb7c",
	"ne":          "0x598980d47c34554370f28685abbf7256a2b3fc65f3669da1546d18a9fa067bd8",
	"nec":         "len=207 keccak=0x72f13981db321da7790cc04fd2e942c9a754e6236a627a03d0b744033aa8740e",
	"proposal-id": "0xead14ec607156ecd04e7fe5dc80caf129d82e02a2ab0c7cd9bf9942fd86b4458",
	"qc":          "len=239 keccak=0x3b0aab4a1dddd5caa84c435c91742adbb68eea95887ec983db47623fb9818713",
	"seal":        "0x07c449c998b686c7442cb69cf073079080085bae61b73923fecf5bc377396b7a",
	"tc":          "len=459 keccak=0x89941d45c0a946e9b91bc685acdbe5c68debdeca1aee238c39c4b9b64ad6f783",
	"tc-high-tip": "len=1347 keccak=0x4c11f6c43fce6a4001578b25808d88daa3e1cdda94835b9936fab51949599b52",
	"timeout":     "0xc90274bc9ee1c904b7cfae9ebb1ef1520eaf440e1bf77e0b79f6e5e500b4c2ba",
	"tip-nec":     "len=1127 keccak=0x14f52ecb47b2d9cbfdd781809b5e30cba6532cb70481acec79f6d0a8df80c13d",
	"tip-tc":      "len=1379 keccak=0x33a2f180eeba26add58c6bb6d055b39428e27ed0cae0bf9f3c22f4af8772c3ed",
	"vote":        "0xe407c7778c731ae28ff74496538ac9f644827771f06cad4d1c18d822a364d350",
}
