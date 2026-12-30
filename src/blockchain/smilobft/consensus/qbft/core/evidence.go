package core

import (
	"bytes"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Evidence against faulty validators. An honest validator signs one PRE-PREPARE, one PREPARE and one COMMIT in a round of
// a height (see the notes of the plan in docs/qbft.md: the safety file keeps it from signing again after a restart). A
// validator of which this node holds two such messages, for one height and round and about two blocks, signed two things
// where one is allowed. The core keeps what it saw of the height and gives such a pair to the backend as Evidence. It is
// detection and a pair of signatures, nothing is done about the validator: the others can vote it out.
//
// What a node sees is what reaches it. A message which does not match this node's proposal is not passed on (handleMsg
// returns an error for it), so two messages meet only at a node which got both.

// The kinds of evidence.
const (
	EvidenceProposal = "proposal" // the proposer signed two PRE-PREPARE messages, with two blocks, for one round
	EvidencePrepare  = "prepare"  // a validator signed two PREPARE messages, for two blocks, in one round
	EvidenceCommit   = "commit"   // a validator signed two COMMIT messages, for two blocks, in one round
)

const (
	// The rounds, around the current one, of which the core keeps what it saw of the votes: a vote is a few hundred bytes.
	evidenceRoundsAhead      = 8
	evidenceVoteRoundsBehind = 16
	// A PRE-PREPARE holds a block (up to 10 MiB), so only the one of the round which the core is in is kept, and only
	// from the proposer of that round: one slot, which nobody else can fill. (The handler refuses a PRE-PREPARE of a lower
	// round before this code is reached, and follows a justified one of a higher round to that round first.)
	// What a validator can have found at one height: a pair of each kind a round, at most this many a kind.
	maxFoundPerSender = 2
	// maxEvidenceMessage bounds what Check takes: a message of the engine is at most 10 MiB.
	maxEvidenceMessage = 10 << 20
)

// Evidence is two signed messages which an honest validator does not make. It can be checked by anyone with the validators
// of its height (Check). Number and Round are the height and the round of both.
type Evidence struct {
	Kind      string           `json:"kind"`
	Number    uint64           `json:"number"`
	Round     uint64           `json:"round"`
	Validator common.Address   `json:"validator"`
	Digests   [2]common.Hash   `json:"digests"`  // the hashes of the two blocks
	Messages  [2]hexutil.Bytes `json:"messages"` // the signed messages, as the validator sent them
}

var errNotEvidence = errors.New("not evidence")

// Size is the number of bytes of the signed messages.
func (e *Evidence) Size() int { return len(e.Messages[0]) + len(e.Messages[1]) }

// signedPair is what one of the two messages says, with its signature checked against the validators of the height.
type signedPair struct {
	msg    *message
	view   *istanbul.View
	digest common.Hash
	block  *types.Block // the proposal of a PRE-PREPARE
}

func evidenceCode(kind string) (uint64, bool) {
	switch kind {
	case EvidenceProposal:
		return msgPreprepare, true
	case EvidencePrepare:
		return msgPrepare, true
	case EvidenceCommit:
		return msgCommit, true
	}
	return 0, false
}

// readSigned decodes a signed message of the engine and gives what it is about. The signature has to be the one of a
// validator of valSet and of the sender which the message names.
func readSigned(payload []byte, valSet istanbul.ValidatorSet) (*signedPair, error) {
	if len(payload) == 0 || len(payload) > maxEvidenceMessage {
		return nil, errNotEvidence
	}
	m := new(message)
	if err := m.FromPayload(payload, func(data, sig []byte) (common.Address, error) {
		return istanbul.CheckValidatorSignature(valSet, data, sig)
	}); err != nil {
		return nil, err
	}
	p := &signedPair{msg: m}
	switch m.Code {
	case msgPreprepare:
		var pre *preprepareMsg
		if err := m.Decode(&pre); err != nil {
			return nil, err
		}
		block, ok := pre.Proposal.(*types.Block)
		if !ok || block == nil || pre.Proposal.Number().Cmp(pre.View.Sequence) != 0 {
			return nil, errNotEvidence
		}
		p.view, p.digest, p.block = pre.View, block.Hash(), block
	case msgPrepare, msgCommit:
		var sub *istanbul.Subject
		if err := m.Decode(&sub); err != nil || sub == nil || !validView(sub.View) {
			return nil, errNotEvidence
		}
		p.view, p.digest = sub.View, sub.Digest
	default:
		return nil, errNotEvidence
	}
	if !validView(p.view) || !p.view.Sequence.IsUint64() || !p.view.Round.IsUint64() {
		return nil, errNotEvidence
	}
	return p, nil
}

// Check is nil when the evidence proves what it says: the two messages are signed by the validator, of one kind, for the
// height and the round, and about two blocks. valSet are the validators of the height. For a proposal parent is the
// hash of the block before it: both blocks have to extend it, which ties the proposals to this chain (a QBFT message
// names no chain, so a PREPARE or a COMMIT can not be tied: such evidence says that the key signed both, here or on
// another chain which used the key).
func (e *Evidence) Check(valSet istanbul.ValidatorSet, parent *common.Hash) error {
	code, ok := evidenceCode(e.Kind)
	if !ok || valSet == nil || e.Digests[0] == e.Digests[1] {
		return errNotEvidence
	}
	var got [2]*signedPair
	for i := range got {
		p, err := readSigned(e.Messages[i], valSet)
		if err != nil {
			return err
		}
		if p.msg.Code != code || p.msg.Address != e.Validator || p.digest != e.Digests[i] ||
			p.view.Sequence.Uint64() != e.Number || p.view.Round.Uint64() != e.Round {
			return errNotEvidence
		}
		if code == msgPreprepare && parent != nil && p.block.ParentHash() != *parent {
			return errNotEvidence
		}
		got[i] = p
	}
	// two different messages: the same bytes twice, or one message with another signature, say nothing (digests differ above)
	if bytes.Equal(e.Messages[0], e.Messages[1]) {
		return errNotEvidence
	}
	return nil
}

// watchKey is one signed message of a kind in a round by a sender.
type watchKey struct {
	code   uint64
	round  uint64
	sender common.Address
}

type watched struct {
	digest  common.Hash
	payload []byte
}

// watch is what the core remembers of one height to find evidence. It is used by the goroutine of the core only.
type watch struct {
	number  uint64
	parent  common.Hash // the hash of the last block: a proposal has to extend it
	seen    map[watchKey]*watched
	found   map[watchKey]struct{} // of these evidence was given: nothing more is read
	foundBy map[watchKey]int      // how many were given of a sender and a kind (the round is 0 here)
}

func newWatch(number uint64, parent common.Hash) *watch {
	return &watch{
		number: number, parent: parent,
		seen:    make(map[watchKey]*watched),
		found:   make(map[watchKey]struct{}),
		foundBy: make(map[watchKey]int),
	}
}

// inWindow tells whether a round is one of which the core keeps what it saw of a kind of message.
func (c *core) inWindow(code, round uint64) bool {
	cur := c.current.Round().Uint64()
	if code == msgPreprepare {
		return round == cur
	}
	return round+evidenceVoteRoundsBehind >= cur && round <= cur+evidenceRoundsAhead
}

// pruneWatch drops what was kept of the rounds below the window (called when the round changes).
func (c *core) pruneWatch() {
	if c.watch == nil || c.current == nil {
		return
	}
	cur := c.current.Round().Uint64()
	behind := func(k watchKey) bool {
		if k.code == msgPreprepare {
			return k.round < cur
		}
		return k.round+evidenceVoteRoundsBehind < cur
	}
	for k := range c.watch.seen {
		if behind(k) {
			delete(c.watch.seen, k)
		}
	}
	for k := range c.watch.found {
		if behind(k) {
			delete(c.watch.found, k)
		}
	}
}

// watchVote looks at a signed PREPARE or COMMIT of this height: the first of a sender in a round is kept, a second one
// for another block is evidence.
func (c *core) watchVote(msg *message, sub *istanbul.Subject) {
	if c.watch == nil || c.current == nil || sub == nil || !validView(sub.View) || !sub.View.Sequence.IsUint64() ||
		sub.View.Sequence.Uint64() != c.watch.number || !sub.View.Round.IsUint64() || !c.inWindow(msg.Code, sub.View.Round.Uint64()) {
		return
	}
	if msg.Code != msgPrepare && msg.Code != msgCommit {
		return
	}
	key := watchKey{msg.Code, sub.View.Round.Uint64(), msg.Address}
	if _, done := c.watch.found[key]; done {
		return
	}
	first, ok := c.watch.seen[key]
	if !ok {
		payload, err := msg.Payload()
		if err != nil {
			return
		}
		c.watch.seen[key] = &watched{digest: sub.Digest, payload: payload}
		return
	}
	if first.digest == sub.Digest {
		return
	}
	second, err := msg.Payload()
	if err != nil {
		return
	}
	kind := EvidencePrepare
	if msg.Code == msgCommit {
		kind = EvidenceCommit
	}
	c.found(key, &Evidence{
		Kind: kind, Number: c.watch.number, Round: key.round, Validator: msg.Address,
		Digests: [2]common.Hash{first.digest, sub.Digest}, Messages: [2]hexutil.Bytes{first.payload, second},
	})
}

// watchPreprepare looks at a PRE-PREPARE of this height, after the core decided that it is from the proposer of its round
// (and, above the round of the core, after it went to that round): the first one of a round is kept, a second one with
// another block is evidence. Only a proposal which extends the last block counts: it is of this chain.
func (c *core) watchPreprepare(msg *message, pre *preprepareMsg) {
	if c.watch == nil || c.current == nil || pre == nil || !validView(pre.View) || !pre.View.Sequence.IsUint64() ||
		pre.View.Sequence.Uint64() != c.watch.number || !pre.View.Round.IsUint64() || !c.inWindow(msgPreprepare, pre.View.Round.Uint64()) {
		return
	}
	block, ok := pre.Proposal.(*types.Block)
	// the number of the block is what the handler checks after this: a proposer must not be able to burn the slot of the
	// round with a first message which is no evidence (Check wants both blocks to be of the height)
	if !ok || block == nil || block.Number().Cmp(pre.View.Sequence) != 0 || block.ParentHash() != c.watch.parent || c.valSet.GetProposer().Address() != msg.Address {
		return
	}
	key := watchKey{msgPreprepare, pre.View.Round.Uint64(), msg.Address}
	if _, done := c.watch.found[key]; done {
		return
	}
	digest := block.Hash()
	first, ok := c.watch.seen[key]
	if !ok {
		payload, err := msg.Payload()
		if err != nil {
			return
		}
		c.watch.seen[key] = &watched{digest: digest, payload: payload}
		return
	}
	if first.digest == digest {
		return
	}
	second, err := msg.Payload()
	if err != nil {
		return
	}
	c.found(key, &Evidence{
		Kind: EvidenceProposal, Number: c.watch.number, Round: key.round, Validator: msg.Address,
		Digests: [2]common.Hash{first.digest, digest}, Messages: [2]hexutil.Bytes{first.payload, second},
	})
}

// found gives evidence to the backend, once for a sender, a kind and a round, and at most maxFoundPerSender a kind at one
// height: a validator which signs a pair in every round of the window costs the node a record for each, and the store
// keeps a few of them anyway. The pair is checked first, as anyone would: if it is not evidence the second message takes the place
// of the first and the round stays open. The first message is not needed any more.
func (c *core) found(key watchKey, e *Evidence) {
	parent := c.watch.parent
	if err := e.Check(c.valSet, &parent); err != nil {
		if w, ok := c.watch.seen[key]; ok {
			w.digest, w.payload = e.Digests[1], e.Messages[1]
		}
		return
	}
	c.watch.found[key] = struct{}{}
	delete(c.watch.seen, key)
	by := watchKey{code: key.code, sender: key.sender}
	if c.watch.foundBy[by]++; c.watch.foundBy[by] > maxFoundPerSender {
		return
	}
	c.logger.Error("QBFT: a validator signed two messages where one is allowed (qbft.getEvidence)",
		"kind", e.Kind, "number", e.Number, "round", e.Round, "validator", e.Validator)
	c.backend.Evidence(e)
}
