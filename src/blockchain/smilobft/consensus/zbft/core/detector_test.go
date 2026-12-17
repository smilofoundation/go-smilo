package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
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

// The aggregator hands the detector every verified vote before it aggregates them, so a vote which was dispatched inside a batch with
// others is seen as well as one which came alone.
func TestObserveVotesSeesEveryVoteOfABatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	committeeSet, keys := NewTestCommitteeSetWithKeys(4)
	members := committeeSet.Committee().Members
	backendMock := interfaces.NewMockBackend(ctrl)
	backendMock.EXPECT().CommitteeByHeight(uint64(7)).Return(committeeSet.Committee(), nil).AnyTimes()
	c := New(backendMock, nil, common.Address{}, log.Root())
	csize := committeeSet.Committee().Len()
	hashA, hashB := common.Hash{0xa}, common.Hash{0xb}
	vote := func(i int, v common.Hash) message.Vote {
		m := &members[i]
		return message.NewPrevote(1, 7, v, makeSigner(keys[m.Address].consensus), m, csize)
	}

	// a batch of the votes for A of all members (the first vote of member 2 is in it), then member 2 votes for B alone
	c.ObserveVotes([]message.Vote{vote(0, hashA), vote(1, hashA), vote(2, hashA), vote(3, hashA)})
	require.Empty(t, c.Evidence())
	c.ObserveVotes([]message.Vote{vote(2, hashB)})
	require.Len(t, c.Evidence(), 1)
	ev, err := staking.DecodeEvidence(c.Evidence()[0][1:])
	require.NoError(t, err)
	require.Equal(t, members[2].Address, ev.Seal)

	// a late vote of an older height does not make the detector forget the height it keeps
	backendMock.EXPECT().CommitteeByHeight(uint64(6)).Return(committeeSet.Committee(), nil).AnyTimes()
	old := message.NewPrevote(1, 6, hashA, makeSigner(keys[members[1].Address].consensus), &members[1], csize)
	c.ObserveVotes([]message.Vote{old})
	c.ObserveVotes([]message.Vote{vote(1, hashB)})
	require.Len(t, c.Evidence(), 2, "member 1 voted A in the batch and now B at the same height and round")

	// the second vote of an equivocation which comes after the core went on to the next heights is still seen, up to detectorHeights back
	backendMock.EXPECT().CommitteeByHeight(gomock.Any()).Return(committeeSet.Committee(), nil).AnyTimes()
	at := func(h uint64, i int, v common.Hash) message.Vote {
		return message.NewPrevote(1, h, v, makeSigner(keys[members[i].Address].consensus), &members[i], csize)
	}
	c.ObserveVotes([]message.Vote{at(20, 0, hashA)})
	c.ObserveVotes([]message.Vote{at(36, 3, hashA)}) // the core is 16 heights ahead
	c.ObserveVotes([]message.Vote{at(20, 0, hashB)})
	require.Len(t, c.Evidence(), 3, "the equivocation of height 20 is found with the detector at 36")
	c.ObserveVotes([]message.Vote{at(37, 3, hashA)})
	c.ObserveVotes([]message.Vote{at(20, 1, hashB)}) // 17 back: forgotten, so this is a first statement
	c.ObserveVotes([]message.Vote{at(20, 1, hashA)})
	require.Len(t, c.Evidence(), 3, "too old: not observed")

	// no panic with an empty batch or a committee error
	c.ObserveVotes(nil)
}

// With the lottery several keys may propose in one round, each its own block: that is not an equivocation of any of them, the evidence is
// a second statement of the same key.
func TestDetectorSeveralProposersInOneRoundAreNotAnEquivocation(t *testing.T) {
	committeeSet, keys := NewTestCommitteeSetWithKeys(4)
	c := &Core{committee: committeeSet, logger: log.Root(), height: big.NewInt(3), detector: newDetector()}
	b := make([]*types.Block, 4)
	for i := range b {
		b[i] = types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(uint64(i + 1))})
	}
	for i := 0; i < 4; i++ {
		m := &committeeSet.Committee().Members[i]
		sign := makeSigner(keys[m.Address].consensus)
		c.detect(message.NewPropose(0, 3, -1, b[i], sign, m)) // four proposers, four blocks, one round
		c.detect(message.NewPropose(0, 3, -1, b[i], sign, m)) // each repeats its own proposal (a relay): not evidence either
	}
	require.Empty(t, c.Evidence(), "four keys, each with one block in the round")
	// the second block of one of them is the evidence, against that key only
	m := &committeeSet.Committee().Members[2]
	c.detect(message.NewPropose(0, 3, -1, b[0], makeSigner(keys[m.Address].consensus), m))
	require.Len(t, c.Evidence(), 1)
	ev, err := staking.DecodeEvidence(c.Evidence()[0][1:])
	require.NoError(t, err)
	require.Equal(t, m.Address, ev.Seal, "the key which signed two blocks")
}
