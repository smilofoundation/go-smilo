package monadbft

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Fast recovery (the paper, arXiv 2502.20692 v4, Algorithms 1, 2 and 4): the leader of a view makes the QC of its own view from the votes
// which the validators send to it as well as to the leader of the next view, and broadcasts it (the backup QC), so that the view goes on
// when the leader of the next view is silent: the validators enter it by the QC and do not wait for a timeout of the view before. And the
// timeouts carry a vote for the tip (TipVote): 2f+1 of them for one block are a QC of the view of the timeouts, which every validator can
// make (timeouts go to everyone), and the leader of the next view proposes on it. Neither is needed for safety (the paper says so): a
// QC is a QC wherever it was made, and the votes are the ones the validators have always given; they are for the time a Byzantine leader
// costs (Theorem 0.A.6: one timeout, and not two).

// qcBudget is how many QCs of one validator are verified in one view of this node: the backup QC, the ones forwarded to a leader, with room
// for a view change in between.
const qcBudget = 6

// qcDuty is a thing done with a QC once: sent to a validator (To), broadcast (To zero), or passed on (passOn).
type qcDuty struct {
	view uint64
	to   common.Address
	hash common.Hash
}

// passOn marks the QC which was passed on to the peers (relay), in qcDuty.to; no validator has this address.
var passOn = common.Address{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

// qcLeaders are the leader of the view of a QC and the one of the next view: the first is the leader of the proposal of that view among the
// validators of the window of its parent, the second the leader of a block which extends the QC's block with the QC. False when the block is
// not known on a chain whose validators change (the window is not).
func (c *Core) qcLeaders(qc *types.MonadQC) (lead, next common.Address, ok bool) {
	if b := c.be.GetBlock(qc.BlockHash); b != nil {
		_, e, okb := blockView(b)
		if !okb || e == nil {
			return lead, next, false
		}
		var k1, k2 bool
		lead, k1 = c.leaderAfter(b.ParentHash(), e.QC.View, qc.View)
		next, k2 = c.leaderAfter(qc.BlockHash, qc.View, qc.View+1)
		return lead, next, k1 && k2
	}
	if c.waits {
		return lead, next, false
	}
	return c.leader(qc.View), c.leader(qc.View + 1), true
}

// voteLeader is the leader of the view of a vote (the one of the proposal the block was voted in), false when it cannot be told.
func (c *Core) voteLeader(v *voteMsg) (common.Address, bool) {
	lead, _, ok := c.qcLeaders(&types.MonadQC{View: v.View, BlockHash: v.BlockHash})
	return lead, ok
}

// pruneFastRecoveryLocked drops what is of the views before the one this node is in (incrementLocked).
func (c *Core) pruneFastRecoveryLocked() {
	for k := range c.qcSent {
		if k.view+1 < c.view {
			delete(c.qcSent, k)
		}
	}
	for k := range c.qcChecks {
		if k.view < c.view {
			delete(c.qcChecks, k)
		}
	}
	for v := range c.propSeen {
		if v+1 < c.view {
			delete(c.propSeen, v)
		}
	}
	for id, v := range c.tipView {
		if v+1 < c.view {
			delete(c.tipView, id)
			delete(c.tipVotes, id)
		}
	}
}

// dutyLocked marks a duty and tells whether it was new.
func (c *Core) dutyLocked(view uint64, to common.Address, hash common.Hash) bool {
	k := qcDuty{view, to, hash}
	if _, ok := c.qcSent[k]; ok {
		return false
	}
	if len(c.qcSent) >= 4*verifiedMax {
		c.qcSent = map[qcDuty]struct{}{}
	}
	c.qcSent[k] = struct{}{}
	return true
}

// reach tells whether a validator can be sent a message directly: any validator, or with a relay only a peer.
func (c *Core) reach(to common.Address) bool {
	return !c.cfg.Relay || to == c.addr || c.be.IsPeer(to)
}

// broadcastQCLocked is BroadcastBackupQC: once.
func (c *Core) broadcastQCLocked(qc *types.MonadQC) {
	if c.noFastRecovery || !c.dutyLocked(qc.View, common.Address{}, qc.BlockHash) {
		return
	}
	if err := c.be.Broadcast(encode(msgQC, qc)); err != nil {
		c.logger.Trace("Broadcast failed", "err", err)
		delete(c.qcSent, qcDuty{qc.View, common.Address{}, qc.BlockHash}) // not done: the next QC of the view tries again
	}
}

// sendQCLocked sends a QC to a validator, once; with a relay through the peers when it is not one.
func (c *Core) sendQCLocked(to common.Address, qc *types.MonadQC) {
	if c.noFastRecovery || to == c.addr || to == (common.Address{}) || !c.dutyLocked(qc.View, to, qc.BlockHash) {
		return
	}
	var err error
	switch {
	case c.reach(to):
		err = c.be.Send(to, encode(msgQC, qc))
	default:
		err = c.be.Forward(encode(msgQC, qc))
	}
	if err != nil {
		c.logger.Trace("QC not sent", "to", to, "err", err)
		delete(c.qcSent, qcDuty{qc.View, to, qc.BlockHash})
	}
}

// qcDutiesLocked is what a validator which has seen a QC of the view before a proposal or a timeout does with it (Alg. 1 line 8-10, Alg. 2
// line 12-15): the leader of the view broadcasts it, and every validator sends it to the leader of the view (and a timeout also to the next
// one). toNext: a timeout, whose QC the leader of the next view may not have.
func (c *Core) qcDutiesLocked(qc *types.MonadQC, toNext bool) {
	if c.noFastRecovery || qc == nil || qc.View == 0 || qc.View+1 < c.view {
		return
	}
	lead, next, ok := c.qcLeaders(qc)
	if !ok {
		return
	}
	if lead == c.addr {
		c.broadcastQCLocked(qc)
		return
	}
	c.sendQCLocked(lead, qc)
	if toNext {
		c.sendQCLocked(next, qc)
	}
}

// onQCMsgLocked is the handling of a QC which a validator sent (Alg. 1 line 28-39): a backup QC from the leader of its view, or a QC sent to
// the leader of its view or to the one of the next view. The cheap checks come first and the budget is charged before the QC is verified.
func (c *Core) onQCMsgLocked(from common.Address, qc *types.MonadQC) error {
	if c.noFastRecovery {
		return nil
	}
	if qc.View == 0 || qc.View+1 < c.view || qc.View > c.view+maxAhead {
		return nil
	}
	// the size of what is asked about, before anything is hashed or fetched: a QC has at most a signature for each validator of the lists of a
	// window, an aggregate and a bitmap. The windows of a chain whose validators change can be larger than the head and the genesis list, so the
	// bound is generous (four times the larger of the two); a QC above it is left alone and not an error (the peer is not dropped: it reaches
	// this validator in a proposal or a timeout if it is real)
	room := c.n
	if sz := c.size(); sz > room {
		room = sz
	}
	room = 4*room + 16
	if len(qc.Sigs) > room || len(qc.Agg) > 192 || len(qc.Signers) > room/8+2 {
		return nil
	}
	lead, next, ok := c.qcLeaders(qc)
	if !ok {
		return nil
	}
	fromLeader := from == lead
	// with a relay the QC comes through any peer: it proves itself, and what it makes a validator do is in its own role
	if !fromLeader && !c.cfg.Relay && lead != c.addr && next != c.addr {
		return nil
	}
	have := c.qcs[qc.View]
	if have != nil && have.BlockHash == qc.BlockHash {
		qc = have // the QC of this view and block which was verified: nothing is checked twice, and what is done with it is done with that one
	} else if _, known := c.verified[rlpHash(qc)]; !known {
		key := checkKey{view: c.view, from: from}
		if c.qcChecks[key] >= qcBudget {
			return nil
		}
		c.qcChecks[key]++
		if err := c.verifyQC(qc); err != nil {
			return fmt.Errorf("monadbft: a QC which does not hold: %w", err)
		}
	}
	c.passQCLocked(qc)
	c.processQCLocked(qc, from) // a QC proves itself: whoever sent it, it moves this validator on
	if lead == c.addr {
		c.broadcastQCLocked(qc)
	}
	if fromLeader && next != c.addr && !c.proposalSeen(qc.View+1) {
		c.sendQCLocked(next, qc)
	}
	if next == c.addr {
		c.proposeOnQCLocked(qc)
	}
	return nil
}

// proposalSeen tells whether a valid proposal of the view came (the paper: a backup QC is not sent to the leader of the next view which has
// proposed already).
func (c *Core) proposalSeen(view uint64) bool {
	_, ok := c.propSeen[view]
	return ok
}

// passQCLocked passes a QC which was verified on to the peers once (a network with a relay), as the message it is: not the bytes which were
// received, which a QC of the same view and block with other signatures could have been.
func (c *Core) passQCLocked(qc *types.MonadQC) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr || !c.dutyLocked(qc.View, passOn, qc.BlockHash) {
		return
	}
	if err := c.be.Forward(encode(msgQC, qc), in.from); err != nil {
		c.logger.Trace("QC not passed on", "err", err)
	}
}

// tipVoteLocked counts the TipVote of a timeout (HandleTimeoutVote): 2f+1 of them for the block of a tip are a QC of the view of the timeout.
// It returns true when the QC moved the view past the one of the timeout, which is then not counted for a TC. The signer was checked against
// the head window with the timeout; here it must be one of the window of the block, as a vote which a leader counts.
func (c *Core) tipVoteLocked(signer, from common.Address, m *timeoutMsg) bool {
	if c.noFastRecovery || m.Tip == nil || m.Tip.Header == nil {
		return false
	}
	hash := m.Tip.Header.Hash()
	w, ok := c.wins.Of(hash)
	if !ok || !w.Has(signer) {
		return false // the block is not known yet (a chain whose validators change), or the validator is not in its window
	}
	id := types.MonadProposalID(hash, m.View)
	set := c.tipVotes[id]
	if set == nil {
		set = map[common.Address][]byte{}
		c.tipVotes[id] = set
		c.tipView[id] = m.View
	}
	if _, dup := set[signer]; dup {
		return false
	}
	set[signer] = m.TipVote
	if !holdsOf(w, set) {
		return false
	}
	qc, err := c.buildQC(w, m.View, hash, set)
	if err != nil {
		c.logger.Error("A QC of tip votes could not be built", "view", m.View, "err", err)
		return false
	}
	// the votes were checked with the timeouts, under the head window; the QC is judged under the window of its block (the keys of a validator
	// can differ between the two), once
	if err := c.chain.VerifyQC(qc); err != nil {
		c.logger.Warn("A QC of tip votes does not hold", "view", m.View, "err", err)
		return false
	}
	delete(c.tipVotes, id)
	delete(c.tipView, id)
	c.remember(rlpHash(qc))
	c.processQCLocked(qc, from)
	c.proposeOnQCLocked(qc)
	return c.view > m.View
}
