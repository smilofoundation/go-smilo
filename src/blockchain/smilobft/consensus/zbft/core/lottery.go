package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/binary"
	"errors"
	"math/big"
	"sort"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
)

// The lottery of the proposer. With it, every member of the committee has a ticket for each round: the output of the VRF of its seal key
// on (parent hash, height, round). A member whose ticket is below the threshold (n members, `winners` of them in expectation) may propose
// in the round, next to the proposer of the round, who may always (so a round is never left without a proposal and the liveness is the
// one of Tendermint). Nobody can know the tickets before the parent block exists, and only the owner of a key can compute its ticket, so
// the proposer of a round cannot be attacked ahead, and a member is a proposer with the probability winners/n each round whatever the
// others do.
//
// The members prevote the proposal with the smallest ticket among the ones they can prevote under the rules of Tendermint (the lines 22
// and 28 of the algorithm), after a short window which starts at the first one. The safety is the one of Tendermint: a member sends one
// prevote per round (the step changes with it), a value only if the rules allow it, and the lock rules do not depend on how a proposal
// was chosen.

const lotteryTag = "ZBFT-LOTTERY/1"

var (
	errNoLotteryProof = errors.New("the proposal has no proof of the lottery")
	errBadLotteryKey  = errors.New("the key of the proof of the lottery is not the key of the signer")
	errBadLotteryVRF  = errors.New("the proof of the lottery is not valid")
	errNotElected     = errors.New("the proposer did not win the lottery of the round and is not the proposer of it")
)

// lotteryBackend is what the backend of a chain with a lottery offers (a backend which has not these methods has no lottery).
type lotteryBackend interface {
	Lottery() (on bool, winners uint64, window time.Duration)
	LotteryProve(alpha []byte) (beta, proof, pub []byte, err error)
}

// lotteryAlpha is the input of the VRF of a round: the parent of the block, the height and the round.
func lotteryAlpha(parent common.Hash, height uint64, round int64) []byte {
	var hr [16]byte
	binary.BigEndian.PutUint64(hr[:8], height)
	binary.BigEndian.PutUint64(hr[8:], uint64(round))
	return crypto.Keccak256([]byte(lotteryTag), parent.Bytes(), hr[:])
}

var two256 = new(big.Int).Lsh(big.NewInt(1), 256)

// lotteryWins says whether a ticket wins among n members when `winners` of them win in expectation: beta / 2^256 < winners / n.
func lotteryWins(beta []byte, n int, winners uint64) bool {
	if n <= 0 {
		return false
	}
	if winners >= uint64(n) {
		return true
	}
	threshold := new(big.Int).Mul(two256, new(big.Int).SetUint64(winners))
	threshold.Div(threshold, big.NewInt(int64(n)))
	return new(big.Int).SetBytes(beta).Cmp(threshold) < 0
}

// lotteryTicket is the ticket of this node for the round: it is drawn when the round starts.
type lotteryTicket struct {
	height   uint64
	round    int64
	eligible bool
	proof    []byte
	pub      []byte
}

func (c *Core) lottery() (lotteryBackend, bool) {
	lb, ok := c.backend.(lotteryBackend)
	if !ok {
		return nil, false
	}
	on, _, _ := lb.Lottery()
	return lb, on
}

// lotteryOn says whether this chain has the lottery of the proposer.
func (c *Core) lotteryOn() bool {
	_, on := c.lottery()
	return on
}

// drawLottery draws the ticket of the node for the round which starts (the parent is the head of the chain).
func (c *Core) drawLottery() {
	c.ticket = nil
	lb, on := c.lottery()
	if !on {
		return
	}
	h, r := c.Height().Uint64(), c.Round()
	alpha := lotteryAlpha(c.backend.HeadBlock().Hash(), h, r)
	beta, proof, pub, err := lb.LotteryProve(alpha)
	if err != nil {
		c.logger.Error("Cannot draw the ticket of the lottery", "err", err)
		return
	}
	_, winners, _ := lb.Lottery()
	t := &lotteryTicket{height: h, round: r, proof: proof, pub: pub}
	t.eligible = c.IsProposer() || lotteryWins(beta, c.CommitteeSet().Committee().Len(), winners)
	c.ticket = t
}

// canPropose says whether the node may propose in the current round: it is the proposer of the round, or it won the lottery.
func (c *Core) canPropose() bool {
	if c.IsProposer() {
		return true
	}
	t := c.ticket
	return t != nil && t.eligible && t.round == c.Round() && t.height == c.Height().Uint64()
}

// lotteryProof is the key and the proof which the proposal of the node carries (none when the chain has no lottery).
func (c *Core) lotteryProof() (key, proof []byte) {
	t := c.ticket
	if t == nil || t.round != c.Round() || t.height != c.Height().Uint64() {
		return nil, nil
	}
	return t.pub, t.proof
}

// lotteryAccept checks the proof of a proposal against the proposer's key and the round, and that the proposer may propose in it. It
// sets the output of the proof on the proposal (the order of the proposals of the round).
func (c *Core) lotteryAccept(proposal *message.Propose) error {
	if !proposal.HasVRF() {
		return errNoLotteryProof
	}
	pub, err := crypto.DecompressPubkey(proposal.VRFKey())
	if err != nil || crypto.PubkeyToAddress(*pub) != proposal.Signer() {
		return errBadLotteryKey
	}
	alpha := lotteryAlpha(proposal.Block().ParentHash(), proposal.H(), proposal.R())
	beta, err := vrf.Verify((*ecdsa.PublicKey)(pub), alpha, proposal.VRFProof())
	if err != nil {
		return errBadLotteryVRF
	}
	if !c.IsFromProposer(proposal.R(), proposal.Signer()) {
		lb, _ := c.lottery()
		_, winners, _ := lb.Lottery()
		if !lotteryWins(beta, c.CommitteeSet().Committee().Len(), winners) {
			return errNotElected
		}
	}
	proposal.SetVRFOutput(beta)
	return nil
}

// lotteryCandidate says whether the node may prevote the verified proposal of the current round under the rules of Tendermint:
// line 22 (a new proposal, when the node is not locked on another value) and line 28 (a proposal of a valid round, with a quorum of
// prevotes in that round, and the lock rules).
func (c *Core) lotteryCandidate(p *message.Propose) bool {
	hash := p.Block().Hash()
	vr := p.ValidRound()
	if vr == -1 {
		return c.lockedRound == -1 || hash == c.lockedValue.Hash()
	}
	if vr >= c.Round() {
		return false
	}
	if c.messages.GetOrCreate(vr).PrevotesPower(hash).Cmp(c.CommitteeSet().Quorum()) < 0 {
		return false
	}
	return c.lockedRound <= vr || hash == c.lockedValue.Hash()
}

// lotteryCandidates are the verified proposals of the current round which the node may prevote, the best ticket first.
func (c *Core) lotteryCandidates() []*message.Propose {
	var out []*message.Propose
	for _, p := range c.curRoundMessages.Proposals() {
		if c.curRoundMessages.IsProposalVerifiedFor(p.Block().Hash()) && c.lotteryCandidate(p) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Rank(), out[j].Rank()
		if cmp := bytes.Compare(a[:], b[:]); cmp != 0 {
			return cmp < 0
		}
		return bytes.Compare(out[i].Signer().Bytes(), out[j].Signer().Bytes()) < 0
	})
	return out
}

// lotteryConsider is called when a proposal or the prevotes of an old round arrive at the step Propose: if there is a proposal to
// prevote, the window of the collection starts (once); the best proposal when it ends is the one the node prevotes.
func (c *Core) lotteryConsider(_ context.Context) {
	if c.step != Propose || c.lotteryTimeout == nil || c.lotteryTimeout.TimerStarted() {
		return
	}
	if len(c.lotteryCandidates()) == 0 {
		return
	}
	lb, _ := c.lottery()
	_, _, window := lb.Lottery()
	c.lotteryTimeout.ScheduleTimeout(window, c.Round(), c.Height(), c.onTimeoutLottery)
}

// handleTimeoutLottery ends the window: the node prevotes the proposal with the smallest ticket among the ones it may prevote.
func (c *Core) handleTimeoutLottery(ctx context.Context, msg TimeoutEvent) {
	if msg.HeightWhenCalled.Cmp(c.Height()) != 0 || msg.RoundWhenCalled != c.Round() || c.step != Propose {
		return
	}
	c.logTimeoutEvent("TimeoutEvent(Lottery): Received", "Lottery", msg)
	best := c.lotteryCandidates()
	if len(best) == 0 {
		return // the timeout of the propose step prevotes nil
	}
	if !c.curRoundMessages.SetPrimary(best[0].Block().Hash()) {
		return
	}
	c.prevoter.SendPrevote(ctx, false)
	c.SetStep(ctx, Prevote)
}

func (c *Core) onTimeoutLottery(r int64, h *big.Int) {
	c.logger.Debug("TimeoutEvent(Lottery): Sent", "round", r, "height", h)
	c.SendEvent(TimeoutEvent{RoundWhenCalled: r, HeightWhenCalled: h, Step: Propose, Lottery: true})
}
