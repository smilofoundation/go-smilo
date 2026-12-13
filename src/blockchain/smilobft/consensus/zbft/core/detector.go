package core

import (
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

// The detector of equivocations. The votes of a round are aggregated as they arrive (BLS), and the signature of one voter cannot be taken
// out of an aggregate, so the detector looks at the votes one by one, after the aggregator checked them and before it aggregates them
// (ObserveVotes, called by the aggregator), and at the proposals and the votes the core handles with one signer: the first statement
// of a signer for (height, round, code) is kept, and a second one which differs is the evidence (staking.Equivocation), which anybody can
// send to the staking account (operation 0x05). The detector keeps the last detectorHeights heights, bounded.

const (
	maxDetectorEntries = 1 << 16
	// detectorHeights is how many heights back the detector keeps the statements: the second vote of an equivocation can come late (after
	// the block, from the stale messages of the aggregator, or from a peer which was behind).
	detectorHeights = 16
	maxEvidenceKept    = 32
)

type statementKey struct {
	height uint64
	round  int64
	code   uint8
	signer common.Address
}

// Detector remembers the first statement of each signer at the current height and the evidence it found.
type Detector struct {
	mu       sync.Mutex
	height   uint64
	seen     map[statementKey]staking.Statement
	evidence []*staking.Equivocation
	known    map[statementKey]bool // the keys with evidence already (one per key and statement kind)
}

func newDetector() *Detector {
	return &Detector{seen: map[statementKey]staking.Statement{}, known: map[statementKey]bool{}}
}

// statementOf is the statement a message of one signer makes. ok is false for an aggregate of several signers (it proves nothing of
// one of them).
func statementOf(msg message.Msg, signer common.Address) (staking.Statement, bool) {
	switch m := msg.(type) {
	case *message.Prevote:
		if m.Signers().Len() != 1 {
			return staking.Statement{}, false
		}
		return staking.Statement{Code: message.PrevoteCode, Height: m.H(), Round: uint64(m.R()), Value: m.Value(), Sig: m.Signature().Marshal()}, true
	case *message.Precommit:
		if m.Signers().Len() != 1 {
			return staking.Statement{}, false
		}
		return staking.Statement{Code: message.PrecommitCode, Height: m.H(), Round: uint64(m.R()), Value: m.Value(), Sig: m.Signature().Marshal()}, true
	case *message.Propose:
		vr := m.ValidRound()
		st := staking.Statement{Code: message.ProposalCode, Height: m.H(), Round: uint64(m.R()), Value: m.Block().Hash(), VRFKey: m.VRFKey(), VRFProof: m.VRFProof(), Sig: m.Signature().Marshal()}
		if vr == -1 {
			st.ValidNil = true
		} else {
			st.ValidRound = uint64(vr)
		}
		return st, true
	}
	return staking.Statement{}, false
}

// Observe takes a verified message of the current height. It returns the evidence when the message contradicts an earlier statement of
// its signer, nil otherwise.
func (d *Detector) Observe(msg message.Msg, signer common.Address) *staking.Equivocation {
	st, ok := statementOf(msg, signer)
	if !ok {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if msg.H()+detectorHeights < d.height {
		return nil // too old: the detector keeps the last detectorHeights heights
	}
	if msg.H() > d.height {
		d.height = msg.H()
		for k := range d.seen {
			if k.height+detectorHeights < d.height {
				delete(d.seen, k)
			}
		}
		for k := range d.known {
			if k.height+detectorHeights < d.height {
				delete(d.known, k)
			}
		}
	}
	key := statementKey{height: st.Height, round: int64(st.Round), code: st.Code, signer: signer}
	first, had := d.seen[key]
	if !had {
		if len(d.seen) < maxDetectorEntries {
			d.seen[key] = st
		}
		return nil
	}
	fi, err1 := first.SignatureInput()
	ni, err2 := st.SignatureInput()
	if err1 != nil || err2 != nil || fi == ni || d.known[key] {
		return nil
	}
	d.known[key] = true
	ev := staking.EvidenceFor(signer, first, st)
	d.evidence = append(d.evidence, ev)
	if len(d.evidence) > maxEvidenceKept {
		d.evidence = d.evidence[1:]
	}
	return ev
}

// Evidence is what the detector found, as the data of the transaction to the staking account (operation 0x05 and the encoding).
func (d *Detector) Evidence() []hexutil.Bytes {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]hexutil.Bytes, 0, len(d.evidence))
	for _, ev := range d.evidence {
		if raw, err := staking.EncodeEvidence(ev); err == nil {
			out = append(out, append([]byte{0x05}, raw...))
		}
	}
	return out
}

// detect is called by the core for each message it handles: the signer is the member of the message.
func (c *Core) detect(msg message.Msg) {
	if c.detector == nil {
		return
	}
	// a diagnostic must never take the consensus down
	defer func() {
		if r := recover(); r != nil {
			c.logger.Error("The detector of equivocations failed", "panic", r)
		}
	}()
	var signer common.Address
	switch m := msg.(type) {
	case *message.Propose:
		signer = m.Signer()
	case *message.Prevote, *message.Precommit:
		v, ok := msg.(message.Vote)
		if !ok || v.Signers().Len() != 1 {
			return
		}
		committee := c.CommitteeSet().Committee()
		idx := v.Signers().FlattenUniq()
		if len(idx) != 1 || idx[0] >= committee.Len() {
			return
		}
		signer = committee.Members[idx[0]].Address
	default:
		return
	}
	if ev := c.detector.Observe(msg, signer); ev != nil {
		raw, _ := staking.EncodeEvidence(ev)
		log.Warn("Equivocation detected: the evidence is the data of a transaction to the staking account (0x05 and this)",
			"signer", signer, "height", msg.H(), "round", msg.R(), "code", msg.Code(), "evidence", hexutil.Encode(raw))
	}
}

// ObserveVotes is called by the aggregator with the votes of a verified batch before it aggregates them: each has one signer, so the
// detector sees every vote and not only those which were dispatched alone. The committee is the one of the height of the vote.
func (c *Core) ObserveVotes(votes []message.Vote) {
	if c.detector == nil || len(votes) == 0 {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			c.logger.Error("The detector of equivocations failed", "panic", r)
		}
	}()
	committee, err := c.backend.CommitteeByHeight(votes[0].H())
	if err != nil || committee == nil {
		return
	}
	for _, v := range votes {
		idx := v.Signers().FlattenUniq()
		if len(idx) != 1 || idx[0] >= committee.Len() {
			continue
		}
		signer := committee.Members[idx[0]].Address
		if ev := c.detector.Observe(v, signer); ev != nil {
			raw, _ := staking.EncodeEvidence(ev)
			log.Warn("Equivocation detected: the evidence is the data of a transaction to the staking account (0x05 and this)",
				"signer", signer, "height", v.H(), "round", v.R(), "code", v.Code(), "evidence", hexutil.Encode(raw))
		}
	}
}

// Evidence is the evidence this node found (for the RPC).
func (c *Core) Evidence() []hexutil.Bytes {
	if c.detector == nil {
		return nil
	}
	return c.detector.Evidence()
}
