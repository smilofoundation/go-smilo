package monadbft

import (
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The validators of a network need not all be peers of each other (Config.Relay, the key "relay" of the genesis). A validator
// which relays passes on the proposals, timeouts and TCs it has checked, passes a vote on towards the leader of the next view,
// and sends what is for one validator through its peers when that validator is not one. What a message says is in its
// signature or its certificate, so it does not matter who delivered it: the peer a message came from is only the one to ask for
// a block. The requests of the recovery (a proposal again after a TC with a high tip) carry no signature, so with a relay the
// leader of the next view signs them (msgSignedRequest): a validator which passes one on, or answers it, knows who asks. Without
// the key nothing of this runs.

// inbound is the message which a validator handles: the peer it came from and the bytes, which are passed on as they are.
type inbound struct {
	from    common.Address
	payload []byte
}

// requestMsg is a request of the recovery which is signed by the leader of the view after the TC: to one validator (To) or to
// every one (the zero address).
type requestMsg struct {
	Kind uint8 // msgProposalRequest or msgNERequest
	To   common.Address
	TC   *types.MonadTC
	Sig  []byte
}

// expectedMax bounds the blocks which a validator waits to pass on.
const expectedMax = 256

// relayAgain is how long the same message is held back before it is passed on again.
func relayAgain(cfg Config) time.Duration {
	if cfg.RoundTimeout < time.Second {
		return time.Second
	}
	return cfg.RoundTimeout
}

// isAuthor tells whether the signer of a message is the validator it speaks for. Without a relay the signer is the peer. With
// one it is any validator: the peer has to be one too (HandleMessage), but the signer may be a validator behind it. A signer
// which is not a validator counts for nothing: it must never make a quorum.
func (c *Core) isAuthor(signer, from common.Address) bool {
	if !c.isValidator(signer) {
		return false
	}
	return c.cfg.Relay || signer == from
}

func hashOf(payload []byte) common.Hash { return common.BytesToHash(crypto.Keccak256(payload)) }

// passOnLocked passes the message which is being handled on to the peers, except the one it came from and the validator which
// signed it. It is called for a message which was checked.
func (c *Core) passOnLocked(signer common.Address, code uint8, view uint64) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr || signer == c.addr {
		return
	}
	if !c.gate.Allow(signer, code, view, c.view, len(in.payload), hashOf(in.payload), c.now()) {
		return
	}
	if err := c.be.Forward(in.payload, in.from, signer); err != nil {
		c.logger.Trace("Message not passed on", "err", err)
	}
}

// passVoteLocked passes a vote on towards the leader of the view after it, which counts it: to the leader when it is a peer, else
// to the peers.
func (c *Core) passVoteLocked(v *voteMsg) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr {
		return
	}
	// the cheap checks first: with BLS keys the check of the signature is a pairing
	if !c.mayBeAuthor(v.Signer, in.from) || !c.gate.InWindow(v.View, c.view) {
		return
	}
	// the window of the voted block, or the superset this node talks to when the block is not known
	w, ok := c.wins.Of(v.BlockHash)
	if !ok {
		w = c.head()
	}
	signer, err := c.voteSigner(w, v.View, v.BlockHash, v.Sig, v.Signer)
	if err != nil || !w.Has(signer) {
		return
	}
	c.passCheckedVoteLocked(v, signer)
}

// passCheckedVoteLocked passes on a vote whose signer is checked (by passVoteLocked, or by the count of the vote which did it already: the
// signature is checked once, a pairing with BLS keys).
func (c *Core) passCheckedVoteLocked(v *voteMsg, signer common.Address) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr || signer == c.addr {
		return
	}
	if !c.gate.Allow(signer, msgVote, v.View, c.view, len(in.payload), hashOf(in.payload), c.now()) {
		return
	}
	// the leaders which count the vote: the one of the next view, and the one of the view of the vote (the backup QC). Each which is a peer
	// gets it; when one is not, the peers do.
	next, known := c.leaderAfter(v.BlockHash, v.View, v.View+1)
	targets := []common.Address{}
	if known {
		targets = append(targets, next)
	}
	if cur, ok := c.voteLeader(v); ok && !c.noFastRecovery && (!known || cur != next) {
		targets = append(targets, cur)
	}
	far := len(targets) == 0
	for _, to := range targets {
		switch {
		case to == c.addr:
		case c.be.IsPeer(to):
			if err := c.be.Send(to, in.payload); err != nil {
				c.logger.Trace("Vote not passed on", "err", err)
			}
		default:
			far = true
		}
	}
	if !far {
		return
	}
	if err := c.be.Forward(in.payload, in.from, signer); err != nil {
		c.logger.Trace("Vote not passed on", "err", err)
	}
}

// sendVoteLocked sends the vote of this validator to the leader of its view and to the one of the next, which counts it. With a
// relay the leader of the next view gets it through the peers when it is not one.
func (c *Core) sendVoteLocked(v *voteMsg) {
	c.extraVoteLocked(v)
	// the leader of the view of the vote is the one of the block which is voted for, the leader of the next view the one of a block which
	// extends it with the QC of the votes
	cur, next := c.leader(v.View), c.leader(v.View+1)
	if b := c.be.GetBlock(v.BlockHash); b != nil {
		if _, e, ok := blockView(b); ok && e != nil {
			if l, known := c.leaderAfter(b.ParentHash(), e.QC.View, v.View); known {
				cur = l
			}
		}
		if l, known := c.leaderAfter(v.BlockHash, v.View, v.View+1); known {
			next = l
		}
	}
	if !c.cfg.Relay {
		c.sendLocked(cur, msgVote, v)
		if next != cur {
			c.sendLocked(next, msgVote, v)
		}
		return
	}
	reach := func(to common.Address) bool { return to == c.addr || c.be.IsPeer(to) }
	if reach(cur) {
		c.sendLocked(cur, msgVote, v)
	}
	if next != cur && reach(next) {
		c.sendLocked(next, msgVote, v)
	}
	if !reach(next) || (!reach(cur) && !c.noFastRecovery) {
		if err := c.be.Forward(encode(msgVote, v)); err != nil {
			c.logger.Trace("Vote not passed on", "err", err)
		}
	}
}

// passNELocked passes a no-endorsement on: it is for the leader of the next view, which may not be a peer.
func (c *Core) passNELocked(ne *neMsg) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr {
		return
	}
	if !c.mayBeAuthor(ne.Signer, in.from) || !c.gate.InWindow(ne.View, c.view) {
		return
	}
	signer, err := c.neSigner(c.head(), ne.View, ne.QCView, ne.Sig, ne.Signer)
	if err != nil || !c.isValidator(signer) {
		return
	}
	c.passOnLocked(signer, msgNE, ne.View)
}

// passResponseLocked passes the block which answers a request on, when this validator passed the request on: nothing else is
// known about a block which has no signature.
func (c *Core) passResponseLocked(b *types.Block) {
	in := c.in
	if !c.cfg.Relay || in == nil {
		return
	}
	if view, ok := c.expected[b.Hash()]; ok {
		c.passOnLocked(common.Address{}, msgProposalResponse, view)
	}
}

// requestHash is what the leader signs in a request: the kind, the validator asked and the TC itself, so that a validator which
// passes the request on cannot put another TC of the view (one with other tips) in its place.
func (c *Core) requestHash(kind uint8, to common.Address, tc *types.MonadTC) common.Hash {
	data, _ := rlp.EncodeToBytes([]interface{}{"monadbft-request", c.genesis, kind, to, tc.View, rlpHash(tc)})
	return crypto.Keccak256Hash(data)
}

// askLocked sends a request of the recovery. With a relay it is signed and goes through the peers too: to the validator when it
// is a peer, else to the peers; to every one it goes to all the peers, which pass it on.
func (c *Core) askLocked(to common.Address, kind uint8, tc *types.MonadTC) {
	if !c.cfg.Relay {
		if to == (common.Address{}) {
			c.broadcastLocked(kind, tc)
		} else {
			c.sendLocked(to, kind, tc)
		}
		return
	}
	sig, err := c.be.Sign(c.requestHash(kind, to, tc))
	if err != nil {
		return
	}
	data := encode(msgSignedRequest, &requestMsg{Kind: kind, To: to, TC: tc, Sig: sig})
	if to != (common.Address{}) && c.be.IsPeer(to) {
		if err := c.be.Send(to, data); err != nil {
			c.logger.Trace("Request not sent", "to", to, "err", err)
		}
		return
	}
	if err := c.be.Broadcast(data); err != nil {
		c.logger.Trace("Request not sent", "err", err)
	}
}

// onSignedRequestLocked handles a request which the leader of the view after the TC signed: it is passed on, and answered when
// it is for this validator (or for all).
func (c *Core) onSignedRequestLocked(from common.Address, rm *requestMsg) error {
	tc := rm.TC
	if tc == nil || tc.HighTip == nil || (rm.Kind != msgProposalRequest && rm.Kind != msgNERequest) {
		return errBadMessage
	}
	if tc.View+1 < c.view || tc.View > c.view+maxAhead {
		return nil
	}
	signer, err := types.JolteonRecover(c.requestHash(rm.Kind, rm.To, tc), rm.Sig)
	if err != nil || signer != c.tcLeader(tc) {
		return fmt.Errorf("monadbft: a request which the leader of the view did not sign")
	}
	if err := c.verifyTC(tc); err != nil {
		return fmt.Errorf("monadbft: a request with a TC which does not hold: %w", err)
	}
	if rm.Kind == msgProposalRequest {
		if len(c.expected) >= expectedMax {
			c.expected = map[common.Hash]uint64{}
		}
		c.expected[tc.HighTip.Header.Hash()] = tc.View
	}
	c.passOnLocked(signer, msgSignedRequest, tc.View)
	if signer == c.addr || (rm.To != (common.Address{}) && rm.To != c.addr) {
		return nil
	}
	return c.onRequestLocked(signer, rm.Kind, tc)
}

// answerLocked sends the answer to a request to the validator which asked: through the peers when it is not one.
func (c *Core) answerLocked(to common.Address, code uint8, v interface{}) {
	if !c.cfg.Relay || to == c.addr || c.be.IsPeer(to) {
		c.sendLocked(to, code, v)
		return
	}
	if err := c.be.Forward(encode(code, v)); err != nil {
		c.logger.Trace("Answer not passed on", "err", err)
	}
}
