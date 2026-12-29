package monadbft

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

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Golden vectors of what a MonadBFT validator sends and writes, made on master before the BLS certificates (v1.17.11.47): the bytes of the votes,
// timeouts, no-endorsements, proposals and signed requests, of the file of safety data, and the hash of a request. A chain without BLS keys has to
// keep them: a change here is a change of the wire format of a chain which exists (types/monadbft_golden_test.go has the certificates).

func goldenKeys(t *testing.T) []*ecdsa.PrivateKey {
	t.Helper()
	var keys []*ecdsa.PrivateKey
	for i := 1; i <= 4; i++ {
		seed := make([]byte, 32)
		seed[31] = byte(i)
		k, err := crypto.ToECDSA(seed)
		require.NoError(t, err)
		keys = append(keys, k)
	}
	return keys
}

func digestOf(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := rlp.EncodeToBytes(v)
	require.NoError(t, err)
	return fmt.Sprintf("len=%d keccak=%s", len(b), crypto.Keccak256Hash(b).Hex())
}

func TestGoldenMessages(t *testing.T) {
	keys := goldenKeys(t)
	genesis := common.HexToHash("0x1234")
	blockHash := common.HexToHash("0xabcdef")
	sign := func(h common.Hash, i int) []byte {
		sig, err := crypto.Sign(h.Bytes(), keys[i])
		require.NoError(t, err)
		return sig
	}
	qc := &types.MonadQC{View: 7, BlockHash: blockHash}
	nec := &types.MonadNEC{View: 9, HighTipQCView: 6}
	tc := &types.MonadTC{View: 8, HighQC: qc}
	for i := 0; i < 3; i++ {
		qc.Sigs = append(qc.Sigs, sign(types.MonadVoteHash(7, blockHash), i))
		nec.Sigs = append(nec.Sigs, sign(types.MonadNEHash(genesis, 9, 6), i))
		tc.Entries = append(tc.Entries, types.MonadTimeout{QCView: 7, Sig: sign(types.MonadTimeoutHash(genesis, 8, 0, 7), i)})
	}
	header := &types.Header{Number: big.NewInt(9), ParentHash: blockHash, MixDigest: types.MonadDigest, Difficulty: big.NewInt(1), Time: 1700000000, GasLimit: 30000000,
		Extra: make([]byte, types.BFTExtraVanity)}
	require.NoError(t, types.SetMonadExtra(header, &types.MonadExtra{BlockView: 9, QC: qc, Seal: []byte{1}}))
	block := types.NewBlockWithHeader(header)
	tip := &types.MonadTip{Header: header, View: 9, Sig: []byte{2}, NEC: nec}

	c := &Core{genesis: genesis}
	got := map[string]string{
		"vote":              digestOf(t, &voteMsg{View: 7, BlockHash: blockHash, Sig: sign(types.MonadVoteHash(7, blockHash), 1)}),
		"timeout-qc":        digestOf(t, &timeoutMsg{View: 8, QC: qc, LastQC: qc, Sig: sign(types.MonadTimeoutHash(genesis, 8, 0, 7), 1)}),
		"timeout-tip":       digestOf(t, &timeoutMsg{View: 9, Tip: tip, TipVote: []byte{3}, LastTC: tc, Sig: sign(types.MonadTimeoutHash(genesis, 9, 9, 7), 1)}),
		"ne":                digestOf(t, &neMsg{View: 9, QCView: 6, Sig: sign(types.MonadNEHash(genesis, 9, 6), 1)}),
		"proposal-fresh":    digestOf(t, &proposalMsg{View: 9, Block: block, Sig: []byte{4}}),
		"proposal-tc":       digestOf(t, &proposalMsg{View: 10, Block: block, Sig: []byte{4}, TC: tc}),
		"proposal-nec":      digestOf(t, &proposalMsg{View: 10, Block: block, Sig: []byte{4}, NEC: nec}),
		"proposal-bind-tc":  digestOf(t, &proposalMsg{View: 10, Block: block, Sig: []byte{4}, TC: tc, Bind: []byte{6}}),
		"proposal-bind-nec": digestOf(t, &proposalMsg{View: 10, Block: block, Sig: []byte{4}, NEC: nec, Bind: []byte{6}}),
		"qc-message":        fmt.Sprintf("%x", crypto.Keccak256(encode(msgQC, qc))),
		"request":           digestOf(t, &requestMsg{Kind: msgNERequest, To: common.Address{1}, TC: tc, Sig: []byte{5}}),
		"request-hash":      c.requestHash(msgNERequest, common.Address{1}, tc).Hex(),
		"safety":            digestOf(t, &safety{View: 9, HighestVoted: 8, Proposed: 7, HighQC: qc, LocalTip: tip, LastTC: tc, Voted: []common.Hash{blockHash}, NESent: []uint64{9}}),
		"safety-no-tip-tc":  digestOf(t, &safety{View: 9, HighestVoted: 8, Proposed: 7, HighQC: qc}),
	}
	for k, v := range got {
		want, ok := golden[k]
		if !ok || want == "" {
			t.Logf("GOLDEN %s = %q", k, v)
			continue
		}
		assert.Equal(t, want, v, k)
	}
	for k := range golden {
		_, ok := got[k]
		assert.True(t, ok, k)
	}
	require.NotEmpty(t, golden["vote"], "the golden vectors are not filled in")
}

var golden = map[string]string{
	"proposal-bind-nec": "len=1000 keccak=0x873a98645f45414b575fce5ef6f00271beccd2f12e68a77ba819de35ac78a35c",
	"proposal-bind-tc":  "len=1252 keccak=0x6fdcc27c73bb43453f1b768ef57d8fb52a9948e9c3f729d7b340ca14b8d03ddb",
	"qc-message":        "8b39efb94bc5fce8c868e3b16d13300928072586057463f2da7a4c1b1144fb6b",
	"ne":                "len=71 keccak=0x72338226f0b5e1627a39409bc1db46265b4d0f01bbc9a1345ce1328d46421ce1",
	"proposal-fresh":    "len=793 keccak=0x8948415145660ef27925dcf2f18d8d08ec8a35b6f94403236ad80e16368693fd",
	"proposal-nec":      "len=999 keccak=0xe75f215a38ffa55eb74b757c38a8f9e696bd4e754c675b04c9a4f0924a0dabf3",
	"proposal-tc":       "len=1251 keccak=0xc1d393529604ea3f4ebde41a4ca24c42daa8dff7a69f68fc146d6ecb5e7f3519",
	"request":           "len=485 keccak=0x1441de89b54e0622952a73307eb88f700e053551db0369099d6d15e713d43cb0",
	"request-hash":      "0xa990851dbd5f2a8acba39421439fd59f21ab8e7c639bb1dcbdb2df91f7bc54d0",
	"safety":            "len=1734 keccak=0x06e31172cd513f8163781c36e69bcdcdbeb8bf932cb676207e25eb17c2d6595a",
	"safety-no-tip-tc":  "len=248 keccak=0x08394c7d8a86846e4c4657f12ae109cac7651f590e021cedf1b7afd717792c0c",
	"timeout-qc":        "len=552 keccak=0xd12c0b6c97104e1b4b9f95fa9cd51e4089a8b0a7fb9730a032ea8f235fbb3b27",
	"timeout-tip":       "len=1527 keccak=0xdd28fa2a70bee8dad8e5466f29a9e3f548d37b0fac1089d228986f55c4aa5c00",
	"vote":              "len=103 keccak=0x365e1e9484a8c3b7b0463f4c4247efe7cb1422b8819e562b4ee61e64b11b2812",
}
