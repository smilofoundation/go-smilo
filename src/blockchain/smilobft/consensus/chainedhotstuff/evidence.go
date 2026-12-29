package chainedhotstuff

import (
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

// evidenceOn tells whether this node keeps evidence.
func (c *Core) evidenceOn() bool { return c.cfg.Evidence != nil }

// resolver gives jevid the windows of the blocks this node has.
func (c *Core) resolver() jevid.Resolver {
	adapt := func(w *Win) jevid.Window { return jevid.Window{Certs: w.Certs, Has: w.Has, Leader: w.Leader} }
	return jevid.Resolver{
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

// sawProposalLocked compares a block which a leader sealed with the first one of its round. The block is not checked beyond its
// seal: two seals of the leader on two blocks of one round are the fault, whatever their certificates are.
func (c *Core) sawProposalLocked(b *types.Block) {
	if !c.evidenceOn() || b.NumberU64() == 0 {
		return
	}
	h := b.Header()
	e, err := types.ExtractJolteonExtra(h)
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
	round, signer, seal, err := jevid.Sealed(h)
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
	if c.altChecks[v.Round] >= altBudget {
		return
	}
	c.altChecks[v.Round]++
	signer, err := w.Certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer)
	if err != nil || !c.isAuthorIn(w, signer, from) {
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
func (c *Core) sawQCLocked(qc *types.JolteonQC) {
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
	for i, x := range [2]*types.JolteonQC{first, qc} {
		w, ok := r.Of(x.Hash)
		if !ok {
			return
		}
		var err error
		if signers[i], err = w.Certs.QCSigners(x); err != nil {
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
	for r := range c.lateChecks {
		if r+1 < round {
			delete(c.lateChecks, r)
		}
	}
}
