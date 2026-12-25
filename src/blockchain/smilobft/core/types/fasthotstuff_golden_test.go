package types

import (
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Golden vectors of the types of a Fast-HotStuff chain, made on master before the BLS certificates (v1.17.11.43): the hashes
// which votes, timeouts and seals sign, and the bytes of the QC, the TC (the AggQC), the extra data, the header. A chain which has no
// BLS keys has to keep all of them: a change here is a change of what a validator signs, or of the hash of an existing block.
// They are deterministic: the keys are made from fixed bytes and the signatures of go-ethereum are deterministic (RFC 6979).

func fastGoldenKeys(t *testing.T) ([]common.Address, []*ecdsa.PrivateKey) {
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

func fastGoldenObjects(t *testing.T) (genesis common.Hash, qc *FastHotStuffQC, tc *FastHotStuffTC, header *Header) {
	t.Helper()
	_, keys := fastGoldenKeys(t)
	genesis = common.HexToHash("0x1234")
	blockHash := common.HexToHash("0xabcdef")
	qc = &FastHotStuffQC{Round: 7, Hash: blockHash}
	for _, k := range keys[:3] {
		sig, err := crypto.Sign(FastHotStuffVoteHash(7, blockHash).Bytes(), k)
		require.NoError(t, err)
		qc.Sigs = append(qc.Sigs, sig)
	}
	tc = &FastHotStuffTC{Round: 8, HighQC: qc}
	for i, k := range keys[:3] {
		hq := uint64(7)
		if i == 2 {
			hq = 6
		}
		sig, err := crypto.Sign(FastHotStuffTimeoutHash(genesis, 8, hq).Bytes(), k)
		require.NoError(t, err)
		tc.Entries = append(tc.Entries, FastHotStuffTimeout{HighQCRound: hq, Sig: sig})
	}
	header = &Header{Number: big.NewInt(9), Difficulty: big.NewInt(1), MixDigest: FastHotStuffDigest, Coinbase: crypto.PubkeyToAddress(keys[1].PublicKey), Time: 1700000000, GasLimit: 30000000}
	extra := &FastHotStuffExtra{Round: 9, QC: qc, TC: tc}
	require.NoError(t, SetFastHotStuffExtra(header, extra))
	seal, err := FastHotStuffSealHash(header)
	require.NoError(t, err)
	extra.Seal, err = crypto.Sign(seal.Bytes(), keys[1])
	require.NoError(t, err)
	require.NoError(t, SetFastHotStuffExtra(header, extra))
	return
}

// digest is the length and the keccak of bytes: the vectors stay short.
func digest(b []byte) string {
	return fmt.Sprintf("len=%d keccak=%s", len(b), crypto.Keccak256Hash(b).Hex())
}

func TestFastHotStuffGoldenVectors(t *testing.T) {
	genesis, qc, tc, header := fastGoldenObjects(t)
	seal, err := FastHotStuffSealHash(header)
	require.NoError(t, err)
	qcBytes, err := rlp.EncodeToBytes(qc)
	require.NoError(t, err)
	tcBytes, err := rlp.EncodeToBytes(tc)
	require.NoError(t, err)
	got := map[string]string{
		"vote":    FastHotStuffVoteHash(7, qc.Hash).Hex(),
		"timeout": FastHotStuffTimeoutHash(genesis, 8, 7).Hex(),
		"seal":    seal.Hex(),
		"header":  header.Hash().Hex(),
		"qc":      digest(qcBytes),
		"tc":      digest(tcBytes),
		"extra":   digest(header.Extra),
	}
	for k, v := range got {
		want, ok := fastGolden[k]
		if !ok || want == "" {
			t.Logf("GOLDEN %s = %q", k, v)
			continue
		}
		assert.Equal(t, want, v, k)
	}
	for k := range fastGolden {
		_, ok := got[k]
		assert.True(t, ok, k)
	}
	require.NotEmpty(t, fastGolden["header"], "the golden vectors are not filled in")
}

// The certificates of the golden vectors verify, and the extra data is canonical.
func TestFastHotStuffGoldenCertificatesVerify(t *testing.T) {
	addrs, _ := fastGoldenKeys(t)
	genesis, qc, tc, header := fastGoldenObjects(t)
	require.NoError(t, qc.Verify(addrs))
	require.NoError(t, tc.Verify(addrs, genesis))
	extra, err := ExtractFastHotStuffExtra(header)
	require.NoError(t, err)
	assert.Equal(t, uint64(9), extra.Round)
}

var fastGolden = map[string]string{
	"vote":    "0xf505f2226f6ce5f55feea2db924179ef0f12ed08763047997f08cefcf6116803",
	"timeout": "0x23829ec37bb06e24a6e1f9ec1aeee55fa891a6500caff7de61437d8731eafdf9",
	"seal":    "0xf34501c20997ed75d05698094713a559f2224a02542130cecf6a822b619e2c27",
	"header":  "0x61963a02f9c65da5529a2b31a5c260ca32edc0c4f7d0a24795963cf664a2019c",
	"qc":      "len=239 keccak=0x5803bc7a9122d5cf7f298993587b812270067201cadd6334e69aaba0f83214ee",
	"tc":      "len=455 keccak=0x925c70e00b3f904eefec67a7a63bafd6ed7eca959fad67e00715519ab79b7ff6",
	"extra":   "len=797 keccak=0x21c9df890ae74f12d3ce38b9cf40bc5287aab5a21fc4b8d77cfe869bb00deb68",
}
