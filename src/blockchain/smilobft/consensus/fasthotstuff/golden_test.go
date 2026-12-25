package fasthotstuff

import (
	"crypto/ecdsa"
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Golden vectors of the messages and of the safety data of a Fast-HotStuff validator, made on master before the BLS certificates
// (v1.17.11.43). A chain without BLS keys keeps these bytes: a vote, a timeout and the file of a validator which was started before.
func TestGoldenMessageBytes(t *testing.T) {
	var keys []*ecdsa.PrivateKey
	for i := 1; i <= 3; i++ {
		seed := make([]byte, 32)
		seed[31] = byte(i)
		k, err := crypto.ToECDSA(seed)
		require.NoError(t, err)
		keys = append(keys, k)
	}
	genesis := common.HexToHash("0x1234")
	hash := common.HexToHash("0xabcdef")
	qc := &types.FastHotStuffQC{Round: 7, Hash: hash}
	for _, k := range keys {
		sig, err := crypto.Sign(types.FastHotStuffVoteHash(7, hash).Bytes(), k)
		require.NoError(t, err)
		qc.Sigs = append(qc.Sigs, sig)
	}
	tc := &types.FastHotStuffTC{Round: 8, HighQC: qc}
	for _, k := range keys {
		sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(genesis, 8, 7).Bytes(), k)
		require.NoError(t, err)
		tc.Entries = append(tc.Entries, types.FastHotStuffTimeout{HighQCRound: 7, Sig: sig})
	}
	vsig, err := crypto.Sign(types.FastHotStuffVoteHash(9, hash).Bytes(), keys[0])
	require.NoError(t, err)
	tsig, err := crypto.Sign(types.FastHotStuffTimeoutHash(genesis, 9, 7).Bytes(), keys[0])
	require.NoError(t, err)

	digest := func(v interface{}) string {
		b, err := rlp.EncodeToBytes(v)
		require.NoError(t, err)
		return fmt.Sprintf("len=%d keccak=%s", len(b), crypto.Keccak256Hash(b).Hex())
	}
	got := map[string]string{
		"vote":            digest(&voteMsg{Round: 9, Hash: hash, Sig: vsig}),
		"timeout":         digest(&timeoutMsg{Round: 9, HighQC: qc, Sig: tsig}),
		"timeout-with-tc": digest(&timeoutMsg{Round: 9, HighQC: qc, TC: tc, Sig: tsig}),
		"safety":          digest(&safety{Round: 9, LastVote: 8, LastTimeout: 7, QCHigh: qc, Proposed: 6}),
		"safety-with-tc":  digest(&safety{Round: 9, LastVote: 8, LastTimeout: 7, QCHigh: qc, Proposed: 6, TC: tc}),
	}
	for k, v := range got {
		want, ok := goldenMessages[k]
		if !ok || want == "" {
			t.Logf("GOLDEN %s = %q", k, v)
			continue
		}
		assert.Equal(t, want, v, k)
	}
	require.NotEmpty(t, goldenMessages["vote"], "the golden vectors are not filled in")
}

var goldenMessages = map[string]string{
	"vote":            "len=103 keccak=0x963dc9b1b0515ce702e75d9a19ceb0495254cccc3b45a3606a5952a6fc690b65",
	"timeout":         "len=311 keccak=0x9515fa37a984335e4bd8dc7cbbf646da7b8c9e97f7b1c1e6473e4642e93d8627",
	"timeout-with-tc": "len=765 keccak=0x17c95c09dd287b2a8da23a9917fbe3455a09e96fce657dc2a8720239dbdf889a",
	"safety":          "len=245 keccak=0xc361e58c8a83751d87ff3287b6e224c6257ef39440cd869b526bdcaa238722ce",
	"safety-with-tc":  "len=701 keccak=0x45602cc1bf59636365610664791cc063f0129adbec4bdb1653aeeaf730f4c5aa",
}
