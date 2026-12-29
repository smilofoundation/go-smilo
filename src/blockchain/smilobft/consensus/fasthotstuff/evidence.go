package fasthotstuff

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Evidence against faulty validators (consensus/jevid): what this node saw of a validator which signed two proposals of a round,
// two votes of a round or took part in two QCs of a round. It is detection and proof: nothing is done about the validator.
// What a node sees is what reaches it. The tables below are kept for the rounds near the current one and are pruned with them.

const (
	// evidenceRounds is how far back a round is compared: a second proposal comes after the QC of the first has moved the round.
	evidenceRounds = 2
	// qcRounds is how many rounds of the first QC are kept, to compare a second one with.
	qcRounds = 64
	// altBudget is how many second votes of a round are verified: each costs a verification (a pairing with BLS keys), and a
	// peer which sends votes in the name of others could spend it. Evidence of that round can be missed, nothing else.
	altBudget = 64
	// badBudget is how many proposals of a round are looked at as a bad proposal: a proposal which does not hold was refused already,
	// and what is reported is checked once more.
	badBudget = 4
	// maxSealed bounds the table of the first proposals.
	maxSealed = 1024
)

// ballot is the first vote of a validator in a round which the leader counted.
type ballot struct {
	hash common.Hash
	sig  []byte
}

type propKey struct {
	round  uint64
	signer common.Address
}

// sealedProp is the first proposal of a leader in a round: its header and the hash of what it sealed.
type sealedProp struct {
	header *types.Header
	seal   common.Hash
}

// EvidenceCodec is what consensus/jevid needs to know of this engine's headers and certificates; it is also what a third party
// checks an entry of fasthotstuff_getEvidence with (jevid.Resolver.Codec).
var EvidenceCodec = &jevid.Codec{
	Sealed: func(h *types.Header) (uint64, common.Address, common.Hash, error) {
		if h == nil || h.Number == nil || h.Number.Sign() == 0 {
			return 0, common.Address{}, common.Hash{}, jevid.ErrNotEvidence
		}
		extra, err := types.CanonicalFastHotStuffExtra(h)
		if err != nil {
			return 0, common.Address{}, common.Hash{}, err
		}
		signer, err := types.FastHotStuffSigner(h)
		if err != nil || signer != h.Coinbase {
			return 0, common.Address{}, common.Hash{}, jevid.ErrNotEvidence
		}
		seal, err := types.FastHotStuffSealHash(h)
		if err != nil {
			return 0, common.Address{}, common.Hash{}, err
		}
		return extra.Round, signer, seal, nil
	},
	DecodeQC: func(b []byte) (*types.JolteonQC, error) {
		qc := new(types.FastHotStuffQC)
		if err := rlp.DecodeBytes(b, qc); err != nil {
			return nil, err
		}
		return qc.AsJolteon(), nil
	},
	Fault: badProof,
}

// roundRuleHolds is the rule of the round of a header (verifyHeader): the round after the one of its QC when there is no TC, or the
// round after the TC with a QC not below the highest QC the TC holds.
func roundRuleHolds(e *types.FastHotStuffExtra) bool {
	if e.QC == nil {
		return false
	}
	if e.TC == nil {
		return e.Round == e.QC.Round+1
	}
	return e.Round == e.TC.Round+1 && e.QC.Round >= e.TC.MaxHighQCRound()
}

// badProof tells whether the proof of a header sealed by its leader does not hold: the QC is not the one of the parent, the QC does
// not verify against the window of its block, the round does not follow from the QC and the TC, or the TC does not verify against
// the window after the block of its highest QC (and its highest QC against the window of its own block). An error is "cannot say":
// the block is not known to the checker, or there is nothing to look at (no QC, round 0 of the QC, a TC without a known genesis).
func badProof(h *types.Header, r jevid.Resolver) (bool, error) {
	e, err := types.CanonicalFastHotStuffExtra(h)
	if err != nil || e.QC == nil {
		return false, jevid.ErrNotEvidence
	}
	if e.QC.Hash != h.ParentHash || !roundRuleHolds(e) {
		return true, nil
	}
	if e.QC.Round > 0 {
		w, ok := r.Of(e.QC.Hash)
		if !ok || w.Certs == nil {
			return false, jevid.ErrNotEvidence
		}
		if verifyQC(w.Certs, e.QC) != nil {
			return true, nil
		}
	}
	if e.TC == nil {
		return false, nil
	}
	hq := e.TC.HighQC
	if hq == nil {
		return true, nil
	}
	if e.TC.MaxHighQCRound() == 0 {
		return false, jevid.ErrNotEvidence // the genesis block is the only one: the checker does not know its hash
	}
	after, ok := r.After(hq.Hash)
	if !ok || after.Certs == nil {
		return false, jevid.ErrNotEvidence
	}
	if verifyTCOnly(after.Certs, e.TC) != nil {
		return true, nil
	}
	of, ok := r.Of(hq.Hash)
	if !ok || of.Certs == nil {
		return false, jevid.ErrNotEvidence
	}
	return verifyQC(of.Certs, hq) != nil, nil
}

// evidenceOn tells whether this node keeps evidence.
func (c *Core) evidenceOn() bool { return c.cfg.Evidence != nil }

// resolver gives jevid the windows of the blocks this node has.
func (c *Core) resolver() jevid.Resolver {
	adapt := func(w *Win) jevid.Window { return jevid.Window{Certs: w.Certs, Has: w.Has, Leader: w.Leader} }
	return jevid.Resolver{
		Codec: EvidenceCodec,
		Of: func(h common.Hash) (jevid.Window, bool) {
			w, ok := c.wins.Of(h)
			if !ok {
				return jevid.Window{}, false
			}
			return adapt(w), true
		},
		After: func(h common.Hash) (jevid.Window, bool) {
			w, ok := c.wins.After(h)
			if !ok || !c.leaderKnown(h) {
				return jevid.Window{}, false
			}
			jw := adapt(w)
			if c.leaders != nil {
				// the leader of a block with a reputation is its parent's draw, not the rotation of the window
				jw.Leader = func(round uint64) common.Address { return c.leaderAfter(h, round) }
			}
			return jw, true
		},
	}
}

// reportLocked checks the evidence and keeps it. It is never kept unless it checks, so a node holds only what proves.
func (c *Core) reportLocked(e *jevid.Evidence) {
	if !c.evidenceOn() || !c.cfg.Evidence.Wanted(e.Kind, e.Round, e.Validators) {
		return
	}
	if err := e.Check(c.resolver()); err != nil {
		c.logger.Error("Signed two things, but the proof does not check", "kind", e.Kind, "round", e.Round, "validators", e.Validators, "err", err)
		return
	}
	if c.cfg.Evidence.Add(e) {
		c.logger.Error("A validator signed two things where one is allowed (getEvidence)", "kind", e.Kind, "round", e.Round, "validators", e.Validators)
	}
}

// errRoundRule is the reason of a bad proposal whose certificates hold but whose round does not follow from them.
var errRoundRule = errors.New("fasthotstuff: the round of the proposal does not follow from its certificates")

// errQCOfAnotherBlock is the reason of a bad proposal whose QC is not the one of its parent.
var errQCOfAnotherBlock = errors.New("fasthotstuff: the QC of the proposal is not for its parent")

// sawBadProposalLocked keeps the proof of a leader which sealed a block whose proof does not hold: its QC or its TC does not verify, or
// the round does not follow from them. The caller has checked the seal and the leader; Check decides again from the header and the
// windows alone. A block which is refused because a block is not known yet is no proof of anything.
func (c *Core) sawBadProposalLocked(b *types.Block, cause error) {
	if !c.evidenceOn() || cause == nil || errors.Is(cause, errBlockUnknown) {
		return
	}
	h := b.Header()
	e, err := types.ExtractFastHotStuffExtra(h)
	if err != nil || e.Round == 0 || c.badChecks[e.Round] >= badBudget {
		return
	}
	if !c.cfg.Evidence.Wanted(jevid.KindBadProposal, e.Round, []common.Address{h.Coinbase}) {
		return
	}
	c.badChecks[e.Round]++
	round, signer, _, err := EvidenceCodec.Sealed(h)
	if err != nil || signer != h.Coinbase {
		return
	}
	enc, err := rlp.EncodeToBytes(h)
	if err != nil {
		return
	}
	ev := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: round, Validators: []common.Address{signer},
		Hashes: [2]common.Hash{h.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}}
	// a proposal which was refused for a reason the checker cannot judge (the genesis certificate, a block it does not know) is no
	// proof and no error: it is not logged as one
	if err := ev.Check(c.resolver()); err != nil {
		c.logger.Debug("A proposal was refused, but it is no proof against its leader", "round", round, "leader", signer)
		return
	}
	if c.cfg.Evidence.Add(ev) {
		c.logger.Error("A leader sealed a proposal whose proof does not hold (getEvidence)", "round", round, "validators", ev.Validators)
	}
}

// sawProposalLocked compares a block which a leader sealed with the first one of its round. The block is not checked beyond its
// seal: two seals of the leader on two blocks of one round are the fault, whatever their certificates are.
func (c *Core) sawProposalLocked(b *types.Block) {
	if !c.evidenceOn() || b.NumberU64() == 0 {
		return
	}
	h := b.Header()
	e, err := types.ExtractFastHotStuffExtra(h)
	if err != nil || e.Round+evidenceRounds < c.round || e.Round > c.round+maxAhead {
		return
	}
	hash := b.Hash()
	if _, ok := c.sawHash[hash]; ok {
		return
	}
	// the leader of the round is the coinbase, before the seal is recovered (that is a signature check)
	leader, ok := c.leaderOf(h.ParentHash, e.Round)
	if !ok || leader != h.Coinbase {
		return
	}
	round, signer, seal, err := EvidenceCodec.Sealed(h)
	if err != nil || signer != h.Coinbase {
		return
	}
	if len(c.sawHash) >= maxSealed {
		c.sawHash = map[common.Hash]struct{}{}
	}
	c.sawHash[hash] = struct{}{}
	key := propKey{round, signer}
	first, ok := c.props[key]
	if !ok {
		if len(c.props) >= maxSealed {
			c.props = map[propKey]*sealedProp{}
		}
		c.props[key] = &sealedProp{header: types.CopyHeader(h), seal: seal}
		return
	}
	if first.seal == seal {
		return // the same block in another encoding, or the same one again
	}
	a, err1 := rlp.EncodeToBytes(first.header)
	d, err2 := rlp.EncodeToBytes(h)
	if err1 != nil || err2 != nil {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindProposal, Round: round, Validators: []common.Address{signer},
		Hashes: [2]common.Hash{first.header.Hash(), hash}, Headers: [2]hexutil.Bytes{a, d}})
}

// sawVoteLocked compares a vote with the first one of its validator in the round, for the leader which counts the votes. It
// does not count anything. A vote of a round whose QC exists is compared too, while the round is kept.
func (c *Core) sawVoteLocked(from common.Address, v *voteMsg, w *Win) {
	if !c.evidenceOn() || v.Round == 0 || len(c.voted[v.Round]) == 0 {
		return
	}
	// there is nothing to compare when every vote of the round is for this block
	other := false
	for _, b := range c.voted[v.Round] {
		if b.hash != v.Hash {
			other = true
			break
		}
	}
	if !other {
		return
	}
	if !c.mayBeAuthor(v.Signer, from) {
		return
	}
	if c.certs.BLS() {
		// the first vote of the claimed validator is known before any pairing is paid
		if prev := c.voted[v.Round][v.Signer]; prev == nil || prev.hash == v.Hash || !c.cfg.Evidence.Wanted(jevid.KindVote, v.Round, []common.Address{v.Signer}) {
			return
		}
	}
	if c.altChecks[v.Round] >= altBudget {
		return
	}
	c.altChecks[v.Round]++
	// the signature is checked before a block is asked for: a vote which is not signed (or not by the validator it names) asks for nothing
	signer, err := w.Certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer)
	if err != nil || !c.isAuthorIn(w, signer, from) {
		return
	}
	// the block is one this node has, of the round the vote says
	b := c.be.GetBlock(v.Hash)
	if b == nil {
		// the sibling of a block which was voted for is not stored: it is asked for, and the vote is looked at again when it comes
		c.parkVoteLocked(from, v)
		return
	}
	if r, ok := blockRound(b); !ok || r != v.Round {
		return
	}
	prev := c.voted[v.Round][signer]
	if prev == nil || prev.hash == v.Hash {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindVote, Round: v.Round, Validators: []common.Address{signer},
		Hashes: [2]common.Hash{prev.hash, v.Hash}, Sigs: [2]hexutil.Bytes{common.CopyBytes(prev.sig), common.CopyBytes(v.Sig)}})
}

// noteLateVoteLocked keeps the first vote of a validator in a round whose QC exists, which is no longer counted: the QC is
// made by a quorum, and the vote of a validator which is not in it (the faulty one) comes after. Only the ballot is kept, for the
// comparison with a second vote of the validator; the vote is checked as a counted one is, within the budget of the round.
func (c *Core) noteLateVoteLocked(from common.Address, v *voteMsg, w *Win) {
	if !c.evidenceOn() || v.Round == 0 || c.lateChecks[v.Round] >= altBudget+c.n || !c.mayBeAuthor(v.Signer, from) {
		return
	}
	if c.certs.BLS() {
		if _, dup := c.voted[v.Round][v.Signer]; dup {
			return
		}
	}
	c.lateChecks[v.Round]++
	signer, err := w.Certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer)
	if err != nil || !c.isAuthorIn(w, signer, from) {
		return
	}
	if _, dup := c.voted[v.Round][signer]; dup {
		return
	}
	if c.voted[v.Round] == nil {
		c.voted[v.Round] = map[common.Address]*ballot{}
	}
	c.voted[v.Round][signer] = &ballot{hash: v.Hash, sig: common.CopyBytes(v.Sig)}
}

// sawQCLocked compares a QC which was checked with the first one of its round: two QCs of one round for two blocks mean that
// every validator in both voted twice.
func (c *Core) sawQCLocked(qc *types.FastHotStuffQC) {
	if !c.evidenceOn() || qc == nil || qc.Round == 0 || qc.Round+qcRounds < c.round {
		return
	}
	first, ok := c.qcs[qc.Round]
	if !ok {
		c.qcs[qc.Round] = qc
		return
	}
	if first.Hash == qc.Hash {
		return
	}
	if _, done := c.certDone[qc.Round]; done {
		return
	}
	c.certDone[qc.Round] = struct{}{}
	r := c.resolver()
	var signers [2][]common.Address
	for i, x := range [2]*types.FastHotStuffQC{first, qc} {
		w, ok := r.Of(x.Hash)
		if !ok {
			return
		}
		var err error
		if signers[i], err = w.Certs.QCSigners(x.AsJolteon()); err != nil {
			return
		}
	}
	guilty := jevid.Both(signers[0], signers[1])
	if len(guilty) == 0 {
		return
	}
	a, err1 := rlp.EncodeToBytes(first)
	d, err2 := rlp.EncodeToBytes(qc)
	if err1 != nil || err2 != nil {
		return
	}
	c.reportLocked(&jevid.Evidence{Kind: jevid.KindCertificate, Round: qc.Round, Validators: guilty,
		Hashes: [2]common.Hash{first.Hash, qc.Hash}, QCs: [2]hexutil.Bytes{a, d}})
}

// pruneEvidenceLocked drops what is older than the rounds which are compared.
func (c *Core) pruneEvidenceLocked(round uint64) {
	for k := range c.props {
		if k.round+evidenceRounds+1 < round {
			delete(c.props, k)
		}
	}
	for r := range c.qcs {
		if r+qcRounds < round {
			delete(c.qcs, r)
		}
	}
	for r := range c.certDone {
		if r+qcRounds < round {
			delete(c.certDone, r)
		}
	}
	for r := range c.altChecks {
		if r+1 < round {
			delete(c.altChecks, r)
		}
	}
	for r := range c.badChecks {
		if r+evidenceRounds+1 < round {
			delete(c.badChecks, r)
		}
	}
	for r := range c.lateChecks {
		if r+1 < round {
			delete(c.lateChecks, r)
		}
	}
}
