package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

func TestLotteryWins(t *testing.T) {
	var zero, max [32]byte
	for i := range max {
		max[i] = 0xff
	}
	// nobody wins with 0 winners, everybody with winners >= n, nobody in a committee of none
	require.False(t, lotteryWins(zero[:], 10, 0))
	require.True(t, lotteryWins(max[:], 10, 10))
	require.True(t, lotteryWins(max[:], 10, 11))
	require.False(t, lotteryWins(zero[:], 0, 3))
	// the smallest output wins, the largest does not, with 2 of 10
	require.True(t, lotteryWins(zero[:], 10, 2))
	require.False(t, lotteryWins(max[:], 10, 2))
	// the threshold is 2/10 of 2^256: just below it wins, at it does not
	thr := new(big.Int).Div(new(big.Int).Mul(two256, big.NewInt(2)), big.NewInt(10))
	below := new(big.Int).Sub(thr, big.NewInt(1)).FillBytes(make([]byte, 32))
	at := thr.FillBytes(make([]byte, 32))
	require.True(t, lotteryWins(below, 10, 2))
	require.False(t, lotteryWins(at, 10, 2))
	// the share of winners is winners/n
	wins := 0
	const rounds = 20000
	for i := 0; i < rounds; i++ {
		var b [32]byte
		_, _ = rand.Read(b[:])
		if lotteryWins(b[:], 10, 2) {
			wins++
		}
	}
	require.InDelta(t, 0.2, float64(wins)/rounds, 0.02)
}

func TestLotteryAlphaDependsOnEverything(t *testing.T) {
	p1, p2 := common.Hash{1}, common.Hash{2}
	base := lotteryAlpha(p1, 5, 0)
	require.Equal(t, base, lotteryAlpha(p1, 5, 0))
	require.NotEqual(t, base, lotteryAlpha(p2, 5, 0), "the parent")
	require.NotEqual(t, base, lotteryAlpha(p1, 6, 0), "the height")
	require.NotEqual(t, base, lotteryAlpha(p1, 5, 1), "the round")
	require.NotEqual(t, lotteryAlpha(p1, 1, 2), lotteryAlpha(p1, 2, 1), "height and round are not exchangeable")
}

// lotteryTestBackend is a mock backend with the key of the node and the parameters of the lottery.
type lotteryTestBackend struct {
	*interfaces.MockBackend
	key     *ecdsa.PrivateKey
	winners uint64
	window  time.Duration
}

func (b *lotteryTestBackend) Lottery() (bool, uint64, time.Duration) {
	return true, b.winners, b.window
}
func (b *lotteryTestBackend) LotteryProve(alpha []byte) ([]byte, []byte, []byte, error) {
	beta, proof, err := vrf.Prove(b.key, alpha)
	return beta, proof, crypto.CompressPubkey(&b.key.PublicKey), err
}

// lotteryProposal is a proposal of the member, with the proof of its ticket for (parent, h, r).
func lotteryProposal(t *testing.T, keys AddressKeyMap, member *types.CommitteeMember, parent *types.Header, h *big.Int, r int64, vr int64, nonce uint64) *message.Propose {
	key := keys[member.Address].node
	_, proof, err := vrf.Prove(key, lotteryAlpha(parent.Hash(), h.Uint64(), r))
	require.NoError(t, err)
	header := &types.Header{Number: h, ParentHash: parent.Hash(), Nonce: types.EncodeNonce(nonce), TxHash: types.EmptyTxsHash}
	block := types.NewBlockWithHeader(header)
	return message.NewProposeVRF(r, h.Uint64(), vr, block, makeSigner(keys[member.Address].consensus), member, crypto.CompressPubkey(&key.PublicKey), proof)
}

func newLotteryCore(t *testing.T, n int, winners uint64) (*Core, *lotteryTestBackend, *gomock.Controller, AddressKeyMap, *types.Header) {
	committeeSet, keys := prepareCommittee(t, n)
	ctrl := gomock.NewController(t)
	me := committeeSet.Committee().Members[0]
	be := &lotteryTestBackend{MockBackend: interfaces.NewMockBackend(ctrl), key: keys[me.Address].node, winners: winners, window: 20 * time.Millisecond}
	parent := &types.Header{Number: big.NewInt(4)}
	messages := message.NewMap()
	c := &Core{
		address:          me.Address,
		backend:          be,
		messages:         messages,
		curRoundMessages: messages.GetOrCreate(2),
		committee:        committeeSet,
		logger:           log.Root(),
		round:            2,
		height:           big.NewInt(5),
		lockedRound:      -1,
		validRound:       -1,
		proposeTimeout:   NewTimeout(Propose, log.Root()),
		lotteryTimeout:   NewTimeout(Propose, log.Root()),
		prevoteTimeout:   NewTimeout(Prevote, log.Root()),
		precommitTimeout: NewTimeout(Precommit, log.Root()),
		syncState:        &SyncState{},
	}
	c.SetDefaultHandlers()
	return c, be, ctrl, keys, parent
}

func TestLotteryAccept(t *testing.T) {
	c, be, ctrl, keys, parent := newLotteryCore(t, 7, 0)
	defer ctrl.Finish()
	members := c.CommitteeSet().Committee().Members
	designated := c.CommitteeSet().GetProposer(2)
	var other *types.CommitteeMember
	for i := range members {
		if members[i].Address != designated.Address {
			other = &members[i]
			break
		}
	}
	h := big.NewInt(5)

	// with no winner the proposer of the round is the only one who can propose, and the proof is checked
	p := lotteryProposal(t, keys, designated, parent, h, 2, -1, 1)
	require.NoError(t, c.lotteryAccept(p))
	require.NotEqual(t, p.Rank(), (&message.Propose{}).Rank(), "the output is set")
	require.True(t, errors.Is(c.lotteryAccept(lotteryProposal(t, keys, other, parent, h, 2, -1, 2)), errNotElected), "errNotElected")

	// with every member winning, others are accepted as well
	be.winners = 7
	require.NoError(t, c.lotteryAccept(lotteryProposal(t, keys, other, parent, h, 2, -1, 3)))

	// no proof
	require.True(t, errors.Is(c.lotteryAccept(message.NewPropose(2, 5, -1, types.NewBlockWithHeader(&types.Header{Number: h, ParentHash: parent.Hash()}), makeSigner(keys[other.Address].consensus), other)), errNoLotteryProof), "errNoLotteryProof")
	// the key of another member: the key does not hash to the signer
	foreign, _ := crypto.GenerateKey()
	_, fproof, _ := vrf.Prove(foreign, lotteryAlpha(parent.Hash(), 5, 2))
	forged := message.NewProposeVRF(2, 5, -1, types.NewBlockWithHeader(&types.Header{Number: h, ParentHash: parent.Hash()}), makeSigner(keys[other.Address].consensus), other, crypto.CompressPubkey(&foreign.PublicKey), fproof)
	require.True(t, errors.Is(c.lotteryAccept(forged), errBadLotteryKey), "errBadLotteryKey")
	// the proof of another round, another parent, or a tampered one
	okKey := keys[other.Address].node
	for name, alpha := range map[string][]byte{
		"round":  lotteryAlpha(parent.Hash(), 5, 3),
		"parent": lotteryAlpha(common.Hash{9}, 5, 2),
		"height": lotteryAlpha(parent.Hash(), 6, 2),
	} {
		_, pr, _ := vrf.Prove(okKey, alpha)
		q := message.NewProposeVRF(2, 5, -1, types.NewBlockWithHeader(&types.Header{Number: h, ParentHash: parent.Hash()}), makeSigner(keys[other.Address].consensus), other, crypto.CompressPubkey(&okKey.PublicKey), pr)
		require.True(t, errors.Is(c.lotteryAccept(q), errBadLotteryVRF), name)
	}
	_, pr, _ := vrf.Prove(okKey, lotteryAlpha(parent.Hash(), 5, 2))
	pr[40] ^= 1
	q := message.NewProposeVRF(2, 5, -1, types.NewBlockWithHeader(&types.Header{Number: h, ParentHash: parent.Hash()}), makeSigner(keys[other.Address].consensus), other, crypto.CompressPubkey(&okKey.PublicKey), pr)
	require.True(t, errors.Is(c.lotteryAccept(q), errBadLotteryVRF), "errBadLotteryVRF")
}

// A node draws its ticket when a round starts; the proposer of the round always can propose, others only when they win.
func TestLotteryDrawAndCanPropose(t *testing.T) {
	c, be, ctrl, _, parent := newLotteryCore(t, 7, 0)
	defer ctrl.Finish()
	be.MockBackend.EXPECT().HeadBlock().Return(types.NewBlockWithHeader(parent)).AnyTimes()
	designated := c.CommitteeSet().GetProposer(c.Round()).Address

	// the proposer of the round
	for _, m := range c.CommitteeSet().Committee().Members {
		if m.Address == designated {
			c.address = m.Address
		}
	}
	be.winners = 0
	_, keys := GenerateCommittee(1) // a key to prove with (the proof is not checked here)
	for _, k := range keys {
		be.key = k.node
	}
	c.drawLottery()
	require.NotNil(t, c.ticket)
	require.True(t, c.canPropose(), "the proposer of the round can propose with no win")
	pub, proof := c.lotteryProof()
	require.Len(t, pub, message.VRFKeySize)
	require.Len(t, proof, message.VRFProofSize)

	// another member, with no winner: cannot; with all winners: can
	for _, m := range c.CommitteeSet().Committee().Members {
		if m.Address != designated {
			c.address = m.Address
			break
		}
	}
	c.drawLottery()
	require.False(t, c.canPropose())
	be.winners = 7
	c.drawLottery()
	require.True(t, c.canPropose())
	// a ticket of another round is of no use
	c.setRound(3)
	require.False(t, c.canPropose() && c.address != c.CommitteeSet().GetProposer(3).Address)
	k, p := c.lotteryProof()
	require.Nil(t, k)
	require.Nil(t, p)
}

// Several winners propose in a round: each is stored (one per signer), the window collects them and the node prevotes the one with the
// smallest ticket; a second proposal of the same signer is refused.
func TestLotteryPrevotesTheBestTicket(t *testing.T) {
	c, be, ctrl, keys, parent := newLotteryCore(t, 7, 7)
	defer ctrl.Finish()
	h := big.NewInt(5)
	members := c.CommitteeSet().Committee().Members

	var wg sync.WaitGroup
	be.MockBackend.EXPECT().VerifyProposal(gomock.Any()).Return(time.Duration(0), nil).AnyTimes()
	be.MockBackend.EXPECT().ProposedBlockHash().Return(common.Hash{}).AnyTimes()
	be.MockBackend.EXPECT().IsProposalStateCached(gomock.Any()).Return(false).AnyTimes()
	wg.Add(3)
	be.MockBackend.EXPECT().ProposalVerified(gomock.Any()).Do(func(_ *types.Block) { wg.Done() }).Times(3)
	fired := make(chan TimeoutEvent, 1)
	be.MockBackend.EXPECT().Post(gomock.Any()).Do(func(ev interface{}) {
		if te, ok := ev.(TimeoutEvent); ok && te.Lottery {
			fired <- te
		}
	}).AnyTimes()

	var props []*message.Propose
	for i := 1; i <= 3; i++ {
		p := lotteryProposal(t, keys, &members[i], parent, h, 2, -1, uint64(i))
		// the proposals come over the wire: unverified, then pre-validated and verified
		un := &message.Propose{}
		require.NoError(t, rlpDecode(p.Payload(), un))
		require.NoError(t, un.PreValidate(c.CommitteeSet().Committee(), false))
		require.NoError(t, un.Validate())
		props = append(props, un)
	}
	// the round proposer is whoever it is; with all winners, the three are accepted
	for _, p := range props {
		require.NoError(t, c.proposer.HandleProposal(context.Background(), p))
	}
	wg.Wait()
	require.Len(t, c.curRoundMessages.Proposals(), 3)

	// a second, other proposal of a signer is not considered
	dup := lotteryProposal(t, keys, &members[1], parent, h, 2, -1, 99)
	un := &message.Propose{}
	require.NoError(t, rlpDecode(dup.Payload(), un))
	require.NoError(t, un.PreValidate(c.CommitteeSet().Committee(), false))
	require.NoError(t, un.Validate())
	require.True(t, errors.Is(c.proposer.HandleProposal(context.Background(), un), constants.ErrAlreadyHaveProposal))

	// the window started with the first proposal and ends: the best ticket is prevoted
	var ev TimeoutEvent
	select {
	case ev = <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("the window of the lottery did not end")
	}
	best := props[0]
	for _, p := range props[1:] {
		a, b := p.Rank(), best.Rank()
		if string(a[:]) < string(b[:]) {
			best = p
		}
	}
	var voted common.Hash
	be.MockBackend.EXPECT().Sign(gomock.Any()).DoAndReturn(makeSigner(keys[c.address].consensus)).Times(1)
	be.MockBackend.EXPECT().Broadcast(gomock.Any(), gomock.Any()).Do(func(_ *types.Committee, m message.Msg) {
		if pv, ok := m.(*message.Prevote); ok {
			voted = pv.Value()
		}
	}).Times(1)
	c.handleTimeoutLottery(context.Background(), ev)
	require.Equal(t, best.Block().Hash(), voted, "the prevote is for the proposal with the smallest ticket")
	require.Equal(t, Prevote, c.step)
	// the vote is the primary proposal of the round
	require.Equal(t, best.Block().Hash(), c.curRoundMessages.ProposalHash())
}

// A node locked on another value does not prevote a proposal for a new value (line 22), and prevotes the proposal of its locked value.
func TestLotteryCandidatesRespectTheLock(t *testing.T) {
	c, _, ctrl, keys, parent := newLotteryCore(t, 7, 7)
	defer ctrl.Finish()
	members := c.CommitteeSet().Committee().Members
	h := big.NewInt(5)
	a := lotteryProposal(t, keys, &members[1], parent, h, 2, -1, 1)
	b := lotteryProposal(t, keys, &members[2], parent, h, 2, -1, 2)
	require.NoError(t, c.lotteryAccept(a))
	require.NoError(t, c.lotteryAccept(b))
	c.curRoundMessages.AddProposal(a, true)
	c.curRoundMessages.AddProposal(b, true)

	require.Len(t, c.lotteryCandidates(), 2, "not locked: both can be prevoted")
	c.lockedRound, c.lockedValue = 0, b.Block()
	cands := c.lotteryCandidates()
	require.Len(t, cands, 1, "locked on b: only b")
	require.Equal(t, b.Block().Hash(), cands[0].Block().Hash())
	// a proposal with a valid round needs the quorum of prevotes of that round
	old := lotteryProposal(t, keys, &members[3], parent, h, 2, 1, 3)
	require.NoError(t, c.lotteryAccept(old))
	c.curRoundMessages.AddProposal(old, true)
	c.lockedRound, c.lockedValue = -1, nil
	require.Len(t, c.lotteryCandidates(), 2, "the proposal of the valid round has no quorum yet")
}

func rlpDecode(payload []byte, v interface{}) error { return rlp.Decode(bytes.NewReader(payload), v) }
