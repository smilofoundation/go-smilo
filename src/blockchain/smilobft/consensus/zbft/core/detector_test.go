package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

func TestDetectorFindsEquivocation(t *testing.T) {
	committeeSet, keys := NewTestCommitteeSetWithKeys(4)
	members := committeeSet.Committee().Members
	m := &members[1]
	sign := makeSigner(keys[m.Address].consensus)
	c := &Core{committee: committeeSet, logger: log.Root(), height: big.NewInt(7), detector: newDetector()}
	csize := committeeSet.Committee().Len()

	pv := func(r int64, v common.Hash) *message.Prevote { return message.NewPrevote(r, 7, v, sign, m, csize) }
	pc := func(r int64, v common.Hash) *message.Precommit { return message.NewPrecommit(r, 7, v, sign, m, csize) }
	hashA, hashB := common.Hash{0xa}, common.Hash{0xb}

	// the same statement twice, and statements which differ in round or code: no evidence
	c.detect(pv(1, hashA))
	c.detect(pv(1, hashA))
	c.detect(pv(2, hashB))
	c.detect(pc(1, hashB))
	require.Empty(t, c.Evidence())

	// a vote for another value in the same round and code: evidence which the chain accepts
	c.detect(pv(1, hashB))
	ev := c.Evidence()
	require.Len(t, ev, 1)
	require.Equal(t, byte(0x05), ev[0][0], "the data of a transaction to the staking account")
	decoded, err := staking.DecodeEvidence(ev[0][1:])
	require.NoError(t, err)
	require.Equal(t, m.Address, decoded.Seal)
	require.Equal(t, uint64(7), decoded.A.Height)
	// the two statements are signed by the key, with the signature input of the chain
	pub := keys[m.Address].consensus.PublicKey()
	for _, st := range []staking.Statement{decoded.A, decoded.B} {
		in, err := st.SignatureInput()
		require.NoError(t, err)
		sig, err := blst.SignatureFromBytes(st.Sig)
		require.NoError(t, err)
		require.True(t, sig.Verify(pub, in[:], false))
	}
	in1, _ := decoded.A.SignatureInput()
	in2, _ := decoded.B.SignatureInput()
	require.NotEqual(t, in1, in2)
	// the same equivocation is reported once, a precommit one is another
	c.detect(pv(1, hashB))
	require.Len(t, c.Evidence(), 1)
	c.detect(pc(1, hashA))
	require.Len(t, c.Evidence(), 2)

	// a vote of another member does not mix with this one
	other := &members[2]
	c.detect(message.NewPrevote(1, 7, hashA, makeSigner(keys[other.Address].consensus), other, csize))
	require.Len(t, c.Evidence(), 2)
	c.detect(message.NewPrevote(1, 7, hashB, makeSigner(keys[other.Address].consensus), other, csize))
	require.Len(t, c.Evidence(), 3)

	// a new height forgets the old ones
	c.detector.Observe(message.NewPrevote(1, 8, hashA, sign, m, csize), m.Address)
	require.Nil(t, c.detector.Observe(message.NewPrevote(1, 8, hashA, sign, m, csize), m.Address))
	require.NotNil(t, c.detector.Observe(message.NewPrevote(1, 8, hashB, sign, m, csize), m.Address))
}

func TestDetectorProposals(t *testing.T) {
	committeeSet, keys := NewTestCommitteeSetWithKeys(4)
	m := &committeeSet.Committee().Members[0]
	sign := makeSigner(keys[m.Address].consensus)
	c := &Core{committee: committeeSet, logger: log.Root(), height: big.NewInt(3), detector: newDetector()}
	b1 := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(1)})
	b2 := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(2)})

	c.detect(message.NewPropose(0, 3, -1, b1, sign, m))
	c.detect(message.NewPropose(0, 3, -1, b1, sign, m))
	require.Empty(t, c.Evidence(), "the same proposal")
	c.detect(message.NewPropose(1, 3, -1, b2, sign, m))
	require.Empty(t, c.Evidence(), "another round")
	c.detect(message.NewPropose(0, 3, -1, b2, sign, m))
	require.Len(t, c.Evidence(), 1, "two blocks in a round")
	// a proposal and its re-proposal with a valid round are two statements too
	c.detect(message.NewPropose(2, 3, -1, b1, sign, m))
	c.detect(message.NewPropose(2, 3, 1, b1, sign, m))
	require.Len(t, c.Evidence(), 2)
	// the evidence of a proposal is accepted by the chain's check of the signature input
	ev, err := staking.DecodeEvidence(c.Evidence()[0][1:])
	require.NoError(t, err)
	for _, st := range []staking.Statement{ev.A, ev.B} {
		in, err := st.SignatureInput()
		require.NoError(t, err)
		sig, _ := blst.SignatureFromBytes(st.Sig)
		require.True(t, sig.Verify(keys[m.Address].consensus.PublicKey(), in[:], false))
	}
}

func TestDetectorIsBoundedAndIgnoresAggregates(t *testing.T) {
	d := newDetector()
	committeeSet, keys := NewTestCommitteeSetWithKeys(4)
	m := &committeeSet.Committee().Members[0]
	sign := makeSigner(keys[m.Address].consensus)
	for i := 0; i < maxEvidenceKept+10; i++ {
		d.Observe(message.NewPrevote(int64(i), 1, common.Hash{1}, sign, m, 4), m.Address)
		require.NotNil(t, d.Observe(message.NewPrevote(int64(i), 1, common.Hash{2}, sign, m, 4), m.Address))
	}
	require.Len(t, d.Evidence(), maxEvidenceKept, "only the latest are kept")
	// nil detector or detect of a message with no signer data does not panic
	c := &Core{logger: log.Root()}
	c.detect(message.NewPrevote(1, 1, common.Hash{1}, sign, m, 4))
	require.Nil(t, c.Evidence())
}
