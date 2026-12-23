package chainedhotstuff

import (
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The validators of a network need not all be peers of each other (Config.Relay, the key "relay" of the genesis). A validator
// which relays passes on the proposals and the timeouts it has checked, and a vote which has to reach the leader of the next
// round goes through its peers when the leader is not one. What a message says is in its signature (a vote, a timeout), its
// seal (a proposal) or its certificate, so it does not matter who delivered it: the peer a message came from is only the one
// to ask for a block. Without the key nothing of this runs.

// inbound is the message which a validator handles: the peer it came from and the bytes, which are passed on as they are.
type inbound struct {
	from    common.Address
	payload []byte
}

// relayAgain is how long the same message is held back before it is passed on again.
func relayAgain(cfg Config) time.Duration {
	if cfg.RoundTimeout < time.Second {
		return time.Second
	}
	return cfg.RoundTimeout
}

// isAuthor tells whether the signer of a message is the validator it speaks for. Without a relay the signer is the peer. With
// one it is any validator: the peer has to be one too (HandleMessage), but the signer may be a validator behind it. A signer
// which is not a validator counts for nothing: it must never make a quorum of votes.
func (c *Core) isAuthor(signer, from common.Address) bool {
	if !c.isValidator(signer) {
		return false
	}
	return c.cfg.Relay || signer == from
}

// mayBeAuthor is the check of isAuthor which needs no signature, for the claim of a message of the BLS form (a pairing is paid
// only for a message which can be accepted): without a relay a message which names another validator than its peer is refused.
func (c *Core) mayBeAuthor(claimed, from common.Address) bool {
	return !c.certs.BLS() || c.cfg.Relay || claimed == from
}

// passOnLocked passes the message which is being handled on to the peers, except the one it came from and the validator which
// signed it. It is called for a message which was checked.
func (c *Core) passOnLocked(signer common.Address, code uint8, round uint64) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr || signer == c.addr {
		return
	}
	if !c.gate.Allow(signer, code, round, c.round, len(in.payload), common.BytesToHash(crypto.Keccak256(in.payload)), c.now()) {
		return
	}
	if err := c.be.Forward(in.payload, in.from, signer); err != nil {
		c.logger.Trace("Message not passed on", "err", err)
	}
}

// passVoteLocked passes a vote on towards the leader of the round after it: to the leader when it is a peer, else to the peers.
func (c *Core) passVoteLocked(v *voteMsg) {
	in := c.in
	if !c.cfg.Relay || in == nil || in.from == c.addr {
		return
	}
	// the cheap checks first: with BLS keys the check of the signature is a pairing
	if !c.gate.InWindow(v.Round, c.round) || !c.isValidator(v.Signer) && c.certs.BLS() {
		return
	}
	signer, err := c.certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer)
	if err != nil || !c.isValidator(signer) || signer == c.addr {
		return
	}
	if !c.gate.Allow(signer, msgVote, v.Round, c.round, len(in.payload), common.BytesToHash(crypto.Keccak256(in.payload)), c.now()) {
		return
	}
	if leader := c.leader(v.Round + 1); c.be.IsPeer(leader) {
		if err := c.be.Send(leader, in.payload); err != nil {
			c.logger.Trace("Vote not passed on", "err", err)
		}
		return
	}
	if err := c.be.Forward(in.payload, in.from, signer); err != nil {
		c.logger.Trace("Vote not passed on", "err", err)
	}
}
