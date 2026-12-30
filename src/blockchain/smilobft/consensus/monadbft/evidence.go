package monadbft

import (
	"bytes"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Evidence against faulty validators (consensus/jevid keeps it): what this node saw of a validator which signed two things where one
// is allowed. It is detection and proof: nothing is done about the validator. What a node sees is what reaches it.
//
// The kinds, and what an honest validator never does (each is written to disk before it is sent: `proposed`, `highestVoted`):
//   - proposal: the leader of a view signed the proposal id of two different blocks (a proposal, or the tip of a timeout or a TC, which
//     holds the same signature). The seal is not what counts here: several blocks can be sealed for a view and only one is proposed.
//   - vote: a validator signed votes of one view for two blocks (a vote, or the TipVote of a timeout, which is a vote in the view of
//     the timeout).
//   - certificate: two QCs of one view for two blocks: every validator in both signed two votes.
//   - badproposal: the leader signed a proposal which does not hold: its block's QC, the TC or the NEC it carries, or the shape of
//     its view. The proposal signature is over the proposal id only, so a TC or NEC which the leader did not sign proves nothing against
//     it: a proposal which has one carries a Bind, the leader's signature over the id and the hashes of the TC and NEC.
//
// A timeout is not evidence (it is sent again with a higher QC), and neither is a no-endorsement (it names no tip, so it cannot be set
// against a vote): both are properties of the design, in docs/monadbft.md.

const (
	// evidenceViews is how far back a view is still compared: a second proposal can come after the QC of the first moved the view.
	evidenceViews = 2
	// qcViews is how many views of the first QC are kept, to compare a second one with.
	qcViews = 64
	// altBudget is how many second votes of a view are verified: each costs a verification (a pairing with BLS keys), and a peer which
	// sends votes in the name of others could spend it. Evidence of that view can be missed, nothing else.
	altBudget = 16
	// propBudget is how many proposals of a view are looked at for the signature of their leader (one recovery each).
	propBudget = 64
	// badBudget is how many proposals of a view which did not hold are reported (a report is checked once more).
	badBudget = 4
	// maxSealed bounds the table of the first proposals and the ids which were looked at.
	maxSealed = 1024
)

// Resolver is what Check needs to know of a chain: its certificate rules (Chain, with its Windows when the validators change by votes)
// and the windows of its blocks. A block which the checker does not have is "cannot say", never evidence.
type Resolver struct {
	Chain types.MonadChain
	Wins  Windows
}

// ballot is the first vote of a validator in a view which this node saw.
type ballot struct {
	hash common.Hash
	sig  []byte
}

// checkKey is who a budget of checks is charged to: the validator which sent the message, in the view of the message. One validator which
// sends junk cannot use the budget of the others (it could blind the evidence against a leader at every node).
type checkKey struct {
	view uint64
	from common.Address
}

type propKey struct {
	view   uint64
	signer common.Address
}

// firstProp is the first proposal of a leader in a view: its header and the signature on its proposal id.
type firstProp struct {
	header *types.Header
	sig    []byte
}

// ruleEnv is what the rules of a proposal ask of a chain: the core's (it caches, and asks for the blocks it does not know) or a checker's.
type ruleEnv interface {
	verifyQC(qc *types.MonadQC) error
	verifyTC(tc *types.MonadTC) error
	verifyTip(t *types.MonadTip) error
	necAfter(nec *types.MonadNEC, parent common.Hash) error
}

// chainEnv is the rules of a proposal against a chain, with no cache.
type chainEnv struct{ chain types.MonadChain }

func (e chainEnv) verifyQC(qc *types.MonadQC) error  { return e.chain.VerifyQC(qc) }
func (e chainEnv) verifyTC(tc *types.MonadTC) error  { return tc.Verify(e.chain) }
func (e chainEnv) verifyTip(t *types.MonadTip) error { return e.chain.VerifyFreshTip(t) }
func (e chainEnv) necAfter(n *types.MonadNEC, parent common.Hash) error {
	return e.chain.VerifyNECAfter(n, parent)
}

// freshShape tells whether a proposal of the view is a fresh one (it made its block): after the QC of the view before, or with an NEC, or
// with a TC which has a high QC.
func freshShape(e *types.MonadExtra, view uint64, tc *types.MonadTC, nec *types.MonadNEC) bool {
	return e.QC.View+1 == view || nec != nil || (tc != nil && tc.HighQC != nil)
}

// freshTip is the tip of a fresh proposal: without the TC when it has an NEC, with a TC which has a high QC otherwise.
func freshTip(h *types.Header, view uint64, sig []byte, tc *types.MonadTC, nec *types.MonadNEC) *types.MonadTip {
	t := &types.MonadTip{Header: h, View: view, Sig: sig}
	switch {
	case nec != nil:
		t.NEC = nec
	case tc != nil && tc.HighQC != nil:
		t.TC = tc
	}
	return t
}

// proposalRules are the rules a proposal has to hold, after the signature of its leader and its Bind (validProposalLocked): the core and
// the checker of evidence run this one function, so they cannot disagree about what a proposal which holds is. The error is the rule
// which does not hold, or the error of the chain (cannotSay tells a block which is not known from a rule which fails).
func proposalRules(env ruleEnv, h *types.Header, view uint64, sig []byte, e *types.MonadExtra, tc *types.MonadTC, nec *types.MonadNEC) error {
	if err := baseRules(env, h, view, e); err != nil {
		return err
	}
	if tc != nil {
		if err := env.verifyTC(tc); err != nil {
			return err
		}
	}
	if nec != nil {
		// the block of a proposal with an NEC extends the parent of the tip, and carries the QC of the tip: the window of the NEC
		if err := env.necAfter(nec, h.ParentHash); err != nil {
			return err
		}
	}
	if e.QC.View+1 == view && (tc != nil || nec != nil) {
		return errors.New("a proposal after the QC of the view before has no TC and no NEC")
	}
	if freshShape(e, view, tc, nec) {
		return env.verifyTip(freshTip(h, view, sig, tc, nec))
	}
	if view <= e.BlockView || tc == nil || view != tc.View+1 || tc.HighTip == nil {
		return errors.New("a proposal again which does not follow a TC with a high tip")
	}
	if tc.HighTip.Header.Hash() != h.Hash() {
		return errors.New("not the block of the high tip")
	}
	return nil
}

// baseRules are the rules of a proposal which do not depend on what it carries beside its block: the view against the block and its QC,
// the QC against the parent, the QC against the chain. Only these (and the shape of a proposal right after the QC of the view before,
// which an honest leader sends with no TC and no NEC) can be proved of a proposal which has none: the signature covers the id only, so
// nothing shows that a proposal which fails the rules for want of a TC or an NEC did not have one.
func baseRules(env ruleEnv, h *types.Header, view uint64, e *types.MonadExtra) error {
	if view < e.BlockView || view <= e.QC.View {
		return errors.New("view below the block view or the QC view")
	}
	if e.QC.BlockHash != h.ParentHash {
		return errors.New("the QC is not the parent's")
	}
	return env.verifyQC(e.QC)
}

// cannotSay tells whether the error of a rule is a block (or window) which is not known: that says nothing of the proposal.
func cannotSay(err error) bool {
	return errors.Is(err, types.ErrMonadBlockUnknown) || errors.Is(err, errBlockUnknown)
}

// ---------------------------------------------------------------------------------------------------------------------
// Check: what a third party runs on an entry of monadbft_getEvidence.

// CheckEvidence is nil when the evidence proves what it says, with the chain and the windows of the blocks. It never says yes to what it
// cannot judge (a block it does not have, a chain whose genesis it does not know).
func CheckEvidence(e *jevid.Evidence, r Resolver) error {
	if e.Round == 0 || len(e.Validators) == 0 || r.Wins == nil || r.Chain.Genesis == (common.Hash{}) {
		return jevid.ErrNotEvidence
	}
	switch e.Kind {
	case jevid.KindProposal:
		return checkProposal(e, r)
	case jevid.KindVote:
		return checkVote(e, r)
	case jevid.KindCertificate:
		return checkCertificate(e, r)
	case jevid.KindBadProposal:
		return checkBadProposal(e, r)
	}
	return jevid.ErrNotEvidence
}

// headerOf decodes an encoded header of the evidence: the hash is the one it names, it is a block above the genesis and its extra data is
// the canonical encoding of a MonadExtra with a QC.
func headerOf(enc []byte, hash common.Hash) (*types.Header, *types.MonadExtra, error) {
	h := new(types.Header)
	if err := rlp.DecodeBytes(enc, h); err != nil || h.Number == nil || h.Number.Sign() == 0 || h.Hash() != hash {
		return nil, nil, jevid.ErrNotEvidence
	}
	e, err := types.ExtractMonadExtra(h)
	if err != nil || e.QC == nil {
		return nil, nil, jevid.ErrNotEvidence
	}
	return h, e, nil
}

// signedProposal tells whether sig is a signature of the validator over the proposal id of the block in the view, and the validator is the
// leader of that view among the validators of the window of a block which extends the parent with the QC the header carries.
func signedProposal(h *types.Header, e *types.MonadExtra, view uint64, sig []byte, who common.Address, r Resolver) error {
	signer, err := types.JolteonRecover(types.MonadProposalID(h.Hash(), view), sig)
	if err != nil || signer != who {
		return jevid.ErrNotEvidence
	}
	w, ok := r.Wins.After(h.ParentHash, e.QC.View)
	if !ok || w.Leader(view) != signer {
		return jevid.ErrNotEvidence
	}
	return nil
}

func checkProposal(e *jevid.Evidence, r Resolver) error {
	if len(e.Validators) != 1 || e.Hashes[0] == e.Hashes[1] {
		return jevid.ErrNotEvidence
	}
	for i := range e.Headers {
		h, x, err := headerOf(e.Headers[i], e.Hashes[i])
		if err != nil {
			return err
		}
		if err := signedProposal(h, x, e.Round, e.Sigs[i], e.Validators[0], r); err != nil {
			return err
		}
	}
	return nil
}

// voteSigner is the validator which signed a vote of the view for the hash, by the certifier of the window of the block.
func voteSigner(w *Win, view uint64, hash common.Hash, sig []byte, claimed common.Address) (common.Address, error) {
	if w.Certs != nil {
		return w.Certs.VoteSigner(view, hash, sig, claimed)
	}
	if claimed != (common.Address{}) {
		return common.Address{}, monadcert.ErrSigner
	}
	return types.JolteonRecover(types.MonadVoteHash(view, hash), sig)
}

func checkVote(e *jevid.Evidence, r Resolver) error {
	if len(e.Validators) != 1 || e.Hashes[0] == e.Hashes[1] {
		return jevid.ErrNotEvidence
	}
	for i := range e.Sigs {
		w, ok := r.Wins.Of(e.Hashes[i])
		if !ok {
			return jevid.ErrNotEvidence
		}
		var claimed common.Address
		if w.Certs != nil {
			claimed = e.Validators[0]
		}
		signer, err := voteSigner(w, e.Round, e.Hashes[i], e.Sigs[i], claimed)
		if err != nil || signer != e.Validators[0] || !w.Has(signer) {
			return jevid.ErrNotEvidence
		}
	}
	return nil
}

func checkCertificate(e *jevid.Evidence, r Resolver) error {
	if e.Hashes[0] == e.Hashes[1] {
		return jevid.ErrNotEvidence
	}
	var signers [2][]common.Address
	for i := range e.QCs {
		qc := new(types.MonadQC)
		if err := rlp.DecodeBytes(e.QCs[i], qc); err != nil || qc.View != e.Round || qc.BlockHash != e.Hashes[i] {
			return jevid.ErrNotEvidence
		}
		var err error
		if signers[i], err = r.Chain.QCSigners(qc); err != nil {
			return jevid.ErrNotEvidence
		}
	}
	both := jevid.Both(signers[0], signers[1])
	if len(both) == 0 || len(both) != len(e.Validators) {
		return jevid.ErrNotEvidence
	}
	for i := range both {
		if both[i] != e.Validators[i] {
			return jevid.ErrNotEvidence
		}
	}
	return nil
}

// attachments decodes the TC and the NEC of an entry (QCs[0], QCs[1]; empty for none). What is kept must be the one encoding of what it
// says: the Bind is over the hash of the encoding.
func attachments(e *jevid.Evidence) (*types.MonadTC, *types.MonadNEC, bool) {
	var tc *types.MonadTC
	var nec *types.MonadNEC
	if len(e.QCs[0]) > 0 {
		tc = new(types.MonadTC)
		if err := rlp.DecodeBytes(e.QCs[0], tc); err != nil {
			return nil, nil, false
		}
		if again, err := rlp.EncodeToBytes(tc); err != nil || !bytes.Equal(again, e.QCs[0]) {
			return nil, nil, false
		}
	}
	if len(e.QCs[1]) > 0 {
		nec = new(types.MonadNEC)
		if err := rlp.DecodeBytes(e.QCs[1], nec); err != nil {
			return nil, nil, false
		}
		if again, err := rlp.EncodeToBytes(nec); err != nil || !bytes.Equal(again, e.QCs[1]) {
			return nil, nil, false
		}
	}
	return tc, nec, true
}

// checkBadProposal: one proposal (Headers[0], Sigs[0]; and for a proposal with a TC or NEC, Sigs[1] the Bind, QCs the TC and NEC) signed
// by the leader of the view, which does not hold.
func checkBadProposal(e *jevid.Evidence, r Resolver) error {
	if len(e.Validators) != 1 || e.Hashes[1] != (common.Hash{}) || len(e.Headers[1]) != 0 || len(e.Sigs[0]) == 0 {
		return jevid.ErrNotEvidence
	}
	h, x, err := headerOf(e.Headers[0], e.Hashes[0])
	if err != nil {
		return err
	}
	if err := signedProposal(h, x, e.Round, e.Sigs[0], e.Validators[0], r); err != nil {
		return err
	}
	tc, nec, ok := attachments(e)
	if !ok {
		return jevid.ErrNotEvidence
	}
	if tc != nil || nec != nil {
		th, nh := types.MonadAttachmentHashes(tc, nec)
		bind, err := types.JolteonRecover(types.MonadBindHash(types.MonadProposalID(h.Hash(), e.Round), th, nh), e.Sigs[1])
		if err != nil || bind != e.Validators[0] {
			return jevid.ErrNotEvidence
		}
	} else if len(e.Sigs[1]) != 0 {
		return jevid.ErrNotEvidence
	}
	// the rules of the core, with this chain: a rule which fails is the fault, a block which is not known is nothing. A proposal which has
	// no TC and no NEC is judged by the rules which do not depend on them, and by the happy path (after the QC of the view before an
	// honest proposal has none): another shape could be an honest proposal which was stripped of what it carried.
	env := chainEnv{r.Chain}
	if tc == nil && nec == nil && x.QC.View+1 != e.Round {
		err = baseRules(env, h, e.Round, x)
	} else {
		err = proposalRules(env, h, e.Round, e.Sigs[0], x, tc, nec)
	}
	if err == nil || cannotSay(err) {
		return jevid.ErrNotEvidence
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// The core: what it keeps and where it looks.

func (c *Core) evidenceOn() bool { return c.cfg.Evidence != nil }

func (c *Core) resolver() Resolver {
	if c.leaders != nil {
		return Resolver{Chain: c.chain, Wins: repWins{c}}
	}
	return Resolver{Chain: c.chain, Wins: c.wins}
}

// repWins is the windows of the core for the checker of the evidence on a chain with a leader reputation: the leader of a view of a window
// is the one of the schedule of its block, not the rotation of the window, and a block whose window headers are not here has no window.
type repWins struct{ c *Core }

func (r repWins) Of(h common.Hash) (*Win, bool) { return r.c.wins.Of(h) }
func (r repWins) After(h common.Hash, qcView uint64) (*Win, bool) {
	w, ok := r.c.wins.After(h, qcView)
	if !ok {
		return nil, false
	}
	if _, known := r.c.leaderAfter(h, qcView, 0); !known {
		return nil, false
	}
	jw := *w
	jw.LeaderFn = func(view uint64) common.Address {
		return func() common.Address { l, _ := r.c.leaderAfter(h, qcView, view); return l }()
	}
	return &jw, true
}
func (r repWins) Head() *Win                  { return r.c.wins.Head() }
func (r repWins) Descends(h common.Hash) bool { return r.c.wins.Descends(h) }

// necAfter is VerifyNECAfter, asking for the block of the window when that is why it could not be judged.
func (c *Core) necAfter(nec *types.MonadNEC, parent common.Hash) error {
	err := c.chain.VerifyNECAfter(nec, parent)
	if err != nil {
		c.askUnknown(err, []common.Hash{parent})
	}
	return err
}

// reportLocked checks the evidence and keeps it. It is never kept unless it checks, so a node holds only what proves.
func (c *Core) reportLocked(e *jevid.Evidence) {
	if !c.evidenceOn() || !c.cfg.Evidence.Wanted(e.Kind, e.Round, e.Validators) {
		return
	}
	if err := CheckEvidence(e, c.resolver()); err != nil {
		// a block this node does not have is not a reason to accuse: it is looked at again when another copy comes
		c.logger.Debug("Signed two things, but the proof does not check", "kind", e.Kind, "view", e.Round, "validators", e.Validators, "err", err)
		return
	}
	if c.cfg.Evidence.Add(e) {
		c.logger.Error("A validator signed two things where one is allowed (getEvidence)", "kind", e.Kind, "view", e.Round, "validators", e.Validators)
	}
}

// sawProposalLocked compares the proposal of a leader with the first one of its view. A proposal which this node does not act on
// (an old view, a sender which is not the leader, a block whose parent is not known yet) is compared too: the signature is the leader's
// whoever sends it, and two proposal ids of one view are the fault whatever the blocks are. The recovery is paid once for an id, within
// a budget for the view.
func (c *Core) sawProposalLocked(from common.Address, p *proposalMsg, e *types.MonadExtra) {
	if !c.evidenceOn() || p.View == 0 || p.View+evidenceViews < c.view || p.View > c.view+maxAhead || p.Block.NumberU64() == 0 {
		return
	}
	id := types.MonadProposalID(p.Block.Hash(), p.View)
	if _, ok := c.sawID[id]; ok {
		return
	}
	lead, known := c.leaderAfter(p.Block.ParentHash(), e.QC.View, p.View)
	key := checkKey{p.View, from}
	if !known || c.propChecks[key] >= propBudget {
		return
	}
	c.propChecks[key]++
	signer, err := types.JolteonRecover(id, p.Sig)
	if err != nil || signer != lead {
		return
	}
	if len(c.sawID) >= maxSealed {
		c.sawID = map[common.Hash]struct{}{}
	}
	c.sawID[id] = struct{}{}
	c.noteSignedLocked(p.Block.Header(), p.View, p.Sig, signer)
}

// noteTipLocked compares a tip which was checked (its signature is the leader's of its view: VerifyFreshTip) with the first proposal of
// its view. A tip is half of a proof by itself, and the tips of timeouts and TCs reach every validator.
func (c *Core) noteTipLocked(t *types.MonadTip) {
	if !c.evidenceOn() || t == nil || t.Header == nil || t.View == 0 || t.View+evidenceViews+1 < c.view || t.View > c.view+maxAhead {
		return
	}
	e, err := types.ExtractMonadExtra(t.Header)
	if err != nil || e.QC == nil {
		return
	}
	lead, known := c.leaderAfter(t.Header.ParentHash, e.QC.View, t.View)
	if !known {
		return
	}
	c.noteSignedLocked(t.Header, t.View, t.Sig, lead)
}

// noteSignedLocked keeps the first proposal of the leader in the view and reports a second one. The signature is checked by the caller.
func (c *Core) noteSignedLocked(h *types.Header, view uint64, sig []byte, signer common.Address) {
	key := propKey{view, signer}
	first, ok := c.props[key]
	if !ok {
		if len(c.props) >= maxSealed {
			c.props = map[propKey]*firstProp{}
		}
		c.props[key] = &firstProp{header: types.CopyHeader(h), sig: common.CopyBytes(sig)}
		return
	}
	hash := h.Hash()
	if first.header.Hash() == hash || !c.cfg.Evidence.Wanted(jevid.KindProposal, view, []common.Address{signer}) {
		return
	}
	a, err1 := rlp.EncodeToBytes(first.header)
	d, err2 := rlp.EncodeToBytes(h)
	if err1 != nil || err2 != nil {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindProposal, Round: view, Validators: []common.Address{signer},
		Hashes:  [2]common.Hash{first.header.Hash(), hash},
		Headers: [2]hexutil.Bytes{a, d},
		Sigs:    [2]hexutil.Bytes{common.CopyBytes(first.sig), common.CopyBytes(sig)}})
}

// noteVoteLocked keeps the first vote of a validator in a view and reports a second one for another block. The signature is checked
// by the caller.
func (c *Core) noteVoteLocked(signer common.Address, view uint64, hash common.Hash, sig []byte) {
	if !c.evidenceOn() || view == 0 || view+evidenceViews < c.view || view > c.view+maxAhead {
		return
	}
	m := c.ballots[view]
	if m == nil {
		m = map[common.Address]*ballot{}
		c.ballots[view] = m
	}
	first, ok := m[signer]
	if !ok {
		m[signer] = &ballot{hash: hash, sig: common.CopyBytes(sig)}
		return
	}
	if first.hash == hash || !c.cfg.Evidence.Wanted(jevid.KindVote, view, []common.Address{signer}) {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindVote, Round: view, Validators: []common.Address{signer},
		Hashes: [2]common.Hash{first.hash, hash}, Sigs: [2]hexutil.Bytes{common.CopyBytes(first.sig), common.CopyBytes(sig)}})
}

// secondVoteLocked looks at a vote which is not counted (the validator has voted in the view, or the view has its QC): its signature
// is checked, within a budget, and it is compared with the first one. With BLS keys the check is a pairing, so the first vote of the
// claimed validator is looked up before it is paid.
func (c *Core) secondVoteLocked(from common.Address, v *voteMsg, w *Win, late bool) (common.Address, bool) {
	if !c.evidenceOn() || v.View == 0 || v.View+evidenceViews < c.view || v.View > c.view+maxAhead || !c.mayBeAuthor(v.Signer, from) {
		return common.Address{}, false
	}
	if c.bls() {
		prev := c.ballots[v.View][v.Signer]
		if (prev != nil && prev.hash == v.BlockHash) || (!late && prev == nil) || !w.Has(v.Signer) {
			return common.Address{}, false // nothing to compare, or nothing which a pairing would add
		}
	}
	budget, limit := c.altChecks, altBudget
	if late {
		budget, limit = c.lateChecks, altBudget+c.n
	}
	key := checkKey{v.View, from}
	if budget[key] >= limit {
		return common.Address{}, false
	}
	budget[key]++
	signer, err := c.voteSigner(w, v.View, v.BlockHash, v.Sig, v.Signer)
	if err != nil || !c.isAuthor(signer, from) || !w.Has(signer) {
		return common.Address{}, false
	}
	c.noteVoteLocked(signer, v.View, v.BlockHash, v.Sig)
	return signer, true // the signature was checked: the caller does not check it again to pass the vote on
}

// sawQCLocked compares a QC which was checked with the first one of its view: two QCs of one view for two blocks mean that every
// validator in both voted twice. A QC which has not been verified is not looked at (it would take the place of the first).
func (c *Core) sawQCLocked(qc *types.MonadQC) {
	if !c.evidenceOn() || qc == nil || qc.View == 0 || qc.View+qcViews < c.view {
		return
	}
	if _, ok := c.verified[rlpHash(qc)]; !ok {
		return
	}
	first, ok := c.qcs[qc.View]
	if !ok {
		if len(c.qcs) >= maxSealed {
			c.qcs = map[uint64]*types.MonadQC{}
		}
		c.qcs[qc.View] = qc
		return
	}
	if first.BlockHash == qc.BlockHash {
		return
	}
	if _, done := c.certDone[qc.View]; done {
		return
	}
	var signers [2][]common.Address
	for i, x := range [2]*types.MonadQC{first, qc} {
		var err error
		if signers[i], err = c.chain.QCSigners(x); err != nil {
			return // not marked: a window which is not known now can be known when the next copy comes
		}
	}
	c.certDone[qc.View] = struct{}{}
	guilty := jevid.Both(signers[0], signers[1])
	if len(guilty) == 0 {
		return
	}
	a, err1 := rlp.EncodeToBytes(first)
	d, err2 := rlp.EncodeToBytes(qc)
	if err1 != nil || err2 != nil {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindCertificate, Round: qc.View, Validators: guilty,
		Hashes: [2]common.Hash{first.BlockHash, qc.BlockHash}, QCs: [2]hexutil.Bytes{a, d}})
}

// sawBadProposalLocked keeps the proof of a leader whose proposal did not hold: the signature of the leader (and its Bind) are already
// checked, and the rule which failed is not a block this node does not know. CheckEvidence decides again from the proposal alone.
func (c *Core) sawBadProposalLocked(from common.Address, p *proposalMsg, lead common.Address, cause error) {
	key := checkKey{p.View, from}
	if !c.evidenceOn() || cause == nil || cannotSay(cause) || c.badChecks[key] >= badBudget ||
		!c.cfg.Evidence.Wanted(jevid.KindBadProposal, p.View, []common.Address{lead}) {
		return
	}
	c.badChecks[key]++
	enc, err := rlp.EncodeToBytes(p.Block.Header())
	if err != nil {
		return
	}
	ev := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: p.View, Validators: []common.Address{lead},
		Hashes: [2]common.Hash{p.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}, Sigs: [2]hexutil.Bytes{common.CopyBytes(p.Sig), common.CopyBytes(p.Bind)}}
	if p.TC != nil {
		if ev.QCs[0], err = rlp.EncodeToBytes(p.TC); err != nil {
			return
		}
	}
	if p.NEC != nil {
		if ev.QCs[1], err = rlp.EncodeToBytes(p.NEC); err != nil {
			return
		}
	}
	c.reportLocked(ev)
}

// pruneEvidenceLocked drops what is older than the views which are compared.
func (c *Core) pruneEvidenceLocked(view uint64) {
	for k := range c.props {
		if k.view+evidenceViews+1 < view {
			delete(c.props, k)
		}
	}
	for v := range c.ballots {
		if v+evidenceViews+1 < view {
			delete(c.ballots, v)
		}
	}
	for v := range c.qcs {
		if v+qcViews < view {
			delete(c.qcs, v)
		}
	}
	for v := range c.certDone {
		if v+qcViews < view {
			delete(c.certDone, v)
		}
	}
	for _, m := range []map[checkKey]int{c.altChecks, c.lateChecks, c.propChecks, c.badChecks} {
		for k := range m {
			if k.view+evidenceViews+1 < view {
				delete(m, k)
			}
		}
	}
}
