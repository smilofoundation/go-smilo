package core

import (
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// evidenceFixture is a leader of view 0 of a chain with BLS certificates which has two blocks to sign over.
type evidenceFixture struct {
	*fixture
	secrets []blst.SecretKey
	a, b    *types.Block
}

func newEvidenceFixture(t *testing.T) *evidenceFixture {
	f := newFixture(t, 4, 0)
	secrets := withBLS(t, f.sys, 1)
	for i := range f.sys.backends {
		if f.sys.backends[i].address == f.c.valSet.GetProposer().Address() {
			f.c = f.sys.backends[i].engine
			f.c.valSet = f.sys.backends[i].vset
			f.c.valSet.CalcProposer(common.Address{}, 0)
			f.c.voted = votedRecord{Height: 1}
		}
	}
	f.c.cert, _ = f.sys.certOf(f.leader(), 1)
	f.c.current = newViewState(view(1, 0), nil)
	f.c.votes, f.c.qcSent, f.c.seen = map[uint64]map[common.Address][]byte{}, map[uint64]bool{}, newSeen()
	return &evidenceFixture{fixture: f, secrets: secrets, a: f.block(f.leader(), 1), b: f.block(f.leader(), 2)}
}

func (f *evidenceFixture) evidence() []*Evidence {
	return f.sys.backends[f.leader()].evidence
}

func (f *evidenceFixture) sign(i int, data []byte) []byte {
	return f.secrets[i].Sign(f.c.cert.Message(data)).Marshal()
}

func (f *evidenceFixture) voteSig(i int, phase uint64, b *types.Block) []byte {
	data, err := signData(phase, view(1, 0), b)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.sign(i, data)
}

// proposal gives the core a PROPOSE of the leader for view 0, signed as signature says.
func (f *evidenceFixture) proposal(b *types.Block, signature []byte) error {
	enc, err := Encode(&proposeMsg{View: view(1, 0), Proposal: b})
	if err != nil {
		f.t.Fatal(err)
	}
	src := f.c.valSet.GetProposer()
	return f.c.handlePropose(&message{Code: msgPropose, Msg: enc, Address: src.Address(), CommittedSeal: signature}, src)
}

// one is the only evidence, and it checks.
func (f *evidenceFixture) one(kind string, phase uint64, guilty ...int) *Evidence {
	f.t.Helper()
	all := f.evidence()
	if len(all) != 1 {
		f.t.Fatalf("%d pieces of evidence, want one", len(all))
	}
	e := all[0]
	if e.Kind != kind || e.Phase != phase || e.Number != 1 || e.View != 0 || len(e.Validators) != len(guilty) {
		f.t.Fatalf("%+v", e)
	}
	for _, i := range guilty {
		found := false
		for _, v := range e.Validators {
			found = found || v == f.sys.backends[i].address
		}
		if !found {
			f.t.Fatalf("validator %d is not named: %+v", i, e)
		}
	}
	if err := e.Check(f.c.cert); err != nil {
		f.t.Fatal(err)
	}
	// a proof which was touched is none
	for what, change := range map[string]func(*Evidence){
		"one signature twice": func(e *Evidence) {
			e.Digests[1], e.Signatures[1], e.Signers[1], e.Headers[1] = e.Digests[0], e.Signatures[0], e.Signers[0], e.Headers[0]
		},
		"one block":           func(e *Evidence) { e.Digests[1] = e.Digests[0] },
		"another block":       func(e *Evidence) { e.Digests[1] = common.Hash{9} },
		"another view":        func(e *Evidence) { e.View++ },
		"a view out of range": func(e *Evidence) { e.View = 1 << 40 },
		"another height":      func(e *Evidence) { e.Number++ },
		"another phase":       func(e *Evidence) { e.Phase = (e.Phase + 1) % 3 },
		"a phase too high":    func(e *Evidence) { e.Phase = 4 },
		"signatures swapped":  func(e *Evidence) { e.Signatures[0], e.Signatures[1] = e.Signatures[1], e.Signatures[0] },
		"nobody":              func(e *Evidence) { e.Validators = nil },
		"another validator": func(e *Evidence) {
			for _, a := range f.c.cert.Order {
				named := false
				for _, v := range e.Validators {
					named = named || v == a
				}
				if !named {
					e.Validators = []common.Address{a}
					return
				}
			}
		},
		"another kind": func(e *Evidence) {
			if e.Kind == EvidenceProposal {
				e.Kind = EvidenceVote
			} else {
				e.Kind = EvidenceProposal
			}
		},
	} {
		other := *e
		change(&other)
		if other.Check(f.c.cert) == nil {
			f.t.Errorf("the changed evidence checks: %s", what)
		}
	}
	if e.Check(nil) == nil {
		f.t.Error("checked without keys")
	}
	return e
}

func TestEvidenceOfTwoProposals(t *testing.T) {
	f := newEvidenceFixture(t)
	leader := f.leader()
	sig := func(b *types.Block) []byte { return f.sign(leader, proposeData(view(1, 0), b.Hash())) }
	// what the leader did not sign is refused, before it is looked at
	if err := f.proposal(f.a, sig(f.b)); !errors.Is(err, errInvalidVoteSignature) {
		t.Fatalf("a first proposal with another signature: %v", err)
	}
	_ = f.proposal(f.a, sig(f.a))
	_ = f.proposal(f.a, sig(f.a))
	// and proves nothing
	if err := f.proposal(f.b, sig(f.a)); !errors.Is(err, errInvalidVoteSignature) {
		t.Fatal("a proposal with another signature was taken")
	}
	if n := len(f.evidence()); n != 0 {
		t.Fatalf("%d pieces of evidence for one block", n)
	}
	_ = f.proposal(f.b, sig(f.b))
	f.one(EvidenceProposal, 0, leader)
}

func TestEvidenceOfTwoVotes(t *testing.T) {
	for name, c := range map[string]struct {
		phase      uint64
		strayFirst bool
		knownB     bool
		want       bool
	}{
		"prepare":                          {phasePrepare, false, false, true},
		"precommit, the other block first": {phasePreCommit, true, false, true},
		"commit of a block seen":           {phaseCommit, false, true, true},
		"commit of a block not seen":       {phaseCommit, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEvidenceFixture(t)
			f.c.current.setProposal(f.a)
			f.c.state = StateVotedPrepare
			f.c.proposer.Store(true)
			if c.knownB {
				f.c.seen.blocks[f.b.Hash()] = f.b
			}
			voter := (f.leader() + 1) % 4
			send := func(b *types.Block, signature []byte) {
				m, src := f.voteMessage(voter, c.phase, 0, b, signature)
				_ = f.c.handleVote(m, src)
			}
			good := func() { send(f.a, f.voteSig(voter, c.phase, f.a)) }
			stray := func() { send(f.b, f.voteSig(voter, c.phase, f.b)) }
			// a vote for another block which the validator did not sign: nothing
			send(f.b, f.voteSig((voter+1)%4, c.phase, f.b))
			good()
			if n := len(f.evidence()); n != 0 {
				t.Fatalf("%d pieces of evidence", n)
			}
			if c.strayFirst {
				f.c.votes = map[uint64]map[common.Address][]byte{}
				stray()
				good()
			} else {
				stray()
			}
			if !c.want {
				if n := len(f.evidence()); n != 0 {
					t.Fatalf("%d pieces of evidence", n)
				}
				return
			}
			f.one(EvidenceVote, c.phase, voter)
		})
	}
}

func TestEvidenceOfTwoCertificates(t *testing.T) {
	for _, phase := range []uint64{phasePrepare, phasePreCommit, phaseCommit} {
		f := newEvidenceFixture(t)
		f.c.current.setProposal(f.a)
		f.c.seen.blocks[f.b.Hash()] = f.b
		certificate := func(b *types.Block, ids ...int) *qc {
			votes := map[common.Address][]byte{}
			for _, i := range ids {
				votes[f.sys.backends[i].address] = f.voteSig(i, phase, b)
			}
			q, err := f.c.certify(phase, b.Hash(), votes)
			if err != nil {
				t.Fatal(err)
			}
			return q
		}
		first := certificate(f.a, 0, 1, 2)
		if err := f.c.verifyQC(first, f.a); err != nil {
			t.Fatal(err)
		}
		// another quorum for the same block is no evidence
		if err := f.c.verifyQC(certificate(f.a, 1, 2, 3), f.a); err != nil {
			t.Fatal(err)
		}
		if n := len(f.evidence()); n != 0 {
			t.Fatalf("%d pieces of evidence for one block", n)
		}
		enc, err := Encode(&qcMsg{QC: certificate(f.b, 1, 2, 3)})
		if err != nil {
			t.Fatal(err)
		}
		src := f.c.valSet.GetProposer()
		if err := f.c.handleQC(&message{Code: msgQC, Msg: enc, Address: src.Address()}, src); err == nil {
			t.Fatal("a certificate of another block was taken")
		}
		e := f.one(EvidenceCertificate, phase, 1, 2)
		e.Validators = e.Validators[:1]
		if e.Check(f.c.cert) == nil {
			t.Fatal("a guilty validator left out")
		}
	}
}

// A leader which proposes one block to one half and another to the other: the validators pass on what they take, and
// those which see both keep the proof. Honest validators are never named.
func TestEvidenceOfAnEquivocatingLeader(t *testing.T) {
	sys := newTestSystem(4, 1500)
	secrets := withBLS(t, sys, 1)
	byz := sys.proposerID(0)
	sys.setDrop(func(from, to int, msg *message) bool { return from == byz && to != byz })
	sys.links = func(a, b int) bool { return true } // the validators pass on what they take
	sys.start(t)
	time.Sleep(200 * time.Millisecond)
	a, b := makeBlockBy(1, 1, sys.backends[byz].address), makeBlockBy(1, 2, sys.backends[byz].address)
	cert, _ := sys.certOf(0, 1)
	var honest []int
	for i := range sys.backends {
		if i != byz {
			honest = append(honest, i)
		}
	}
	for n, i := range honest {
		blk := b
		if n == 0 {
			blk = a
		}
		signature := secrets[byz].Sign(cert.Message(proposeData(view(1, 0), blk.Hash()))).Marshal()
		raw := sys.signedBy(t, byz, msgPropose, &proposeMsg{View: view(1, 0), Proposal: blk}, signature)
		target := sys.backends[i]
		go func() { _ = target.events.Post(istanbul.MessageEvent{Payload: raw}) }()
	}
	sys.request(1)
	sys.waitCommits(t, honest, 1, 40*time.Second)
	found := 0
	for _, i := range honest {
		for _, e := range sys.backends[i].evidence {
			found++
			if e.Kind != EvidenceProposal || len(e.Validators) != 1 || e.Validators[0] != sys.backends[byz].address {
				t.Fatalf("validator %d: %+v", i, e)
			}
			if err := e.Check(cert); err != nil {
				t.Fatal(err)
			}
		}
	}
	if found == 0 {
		t.Fatal("nobody kept the proof")
	}
}
