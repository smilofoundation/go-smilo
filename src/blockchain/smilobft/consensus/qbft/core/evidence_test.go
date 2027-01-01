package core

import (
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// evidenceFixture is a core which is not running, in height one and round one, with a watch of that height whose parent
// block is the genesis block of the test network, the parent of the blocks which makeBlockBy makes for height one.
type evidenceFixture struct {
	*justificationFixture
	back *testBackend
}

func genesisHash() common.Hash { return makeBlock(0).Hash() }

func newEvidenceFixture(t *testing.T, n int) *evidenceFixture {
	f := &evidenceFixture{justificationFixture: newJustificationFixture(t, n)}
	f.back = f.sys.backends[0]
	f.c.watch = newWatch(1, genesisHash())
	return f
}

// send gives the core a signed message the way the network does.
func (f *evidenceFixture) send(payload []byte) { _ = f.c.handleMsg(payload) }

func (f *evidenceFixture) vote(id int, code uint64, round int64, block *types.Block) []byte {
	var seal []byte
	if code == msgCommit {
		seal = make([]byte, 65)
	}
	return f.sys.signedBy(f.t, id, code, &istanbul.Subject{View: view(1, round), Digest: block.Hash()}, seal)
}

func (f *evidenceFixture) preprepare(id int, round int64, block *types.Block) []byte {
	return f.sys.signedBy(f.t, id, msgPreprepare, &preprepareMsg{View: view(1, round), Proposal: block}, nil)
}

func (f *evidenceFixture) found() []*Evidence { return f.back.foundEvidence() }

// one asserts that exactly one record was found, of the kind, and that it checks against the validators of the height.
func (f *evidenceFixture) one(kind string, validator int, round uint64) *Evidence {
	f.t.Helper()
	got := f.found()
	if len(got) != 1 {
		f.t.Fatalf("%d records found, want 1: %+v", len(got), got)
	}
	e := got[0]
	if e.Kind != kind || e.Validator != f.sys.backends[validator].address || e.Number != 1 || e.Round != round {
		f.t.Fatalf("record %s of %v in round %d of height %d", e.Kind, e.Validator, e.Round, e.Number)
	}
	zero := genesisHash()
	if err := e.Check(f.c.valSet, &zero); err != nil {
		f.t.Fatalf("the record does not check: %v", err)
	}
	return e
}

func TestEvidenceOfTwoPreparesAndTwoCommits(t *testing.T) {
	for _, tc := range []struct {
		code uint64
		kind string
	}{{msgPrepare, EvidencePrepare}, {msgCommit, EvidenceCommit}} {
		f := newEvidenceFixture(t, 4)
		f.send(f.vote(1, tc.code, 1, f.a))
		if len(f.found()) != 0 {
			t.Fatalf("%s: evidence from one message", tc.kind)
		}
		f.send(f.vote(1, tc.code, 1, f.a)) // the same message again
		f.send(f.vote(2, tc.code, 1, f.b)) // another validator says another block: allowed (it is not the same validator)
		if len(f.found()) != 0 {
			t.Fatalf("%s: evidence from the same message twice or from two validators", tc.kind)
		}
		f.send(f.vote(1, tc.code, 1, f.b))
		e := f.one(tc.kind, 1, 1)
		if e.Digests != [2]common.Hash{f.a.Hash(), f.b.Hash()} {
			t.Fatalf("%s: digests %v", tc.kind, e.Digests)
		}
		// a third message says nothing new: one record for a validator, a kind and a round
		f.send(f.vote(1, tc.code, 1, makeSaltedBlock(1, 9)))
		f.send(f.vote(1, tc.code, 1, makeSaltedBlock(1, 10)))
		if len(f.found()) != 1 {
			t.Fatalf("%s: a third message made a second record", tc.kind)
		}
	}
}

func TestNoEvidenceFromWhatAnHonestValidatorSigns(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	for _, m := range [][]byte{
		f.vote(1, msgPrepare, 1, f.a), f.vote(1, msgPrepare, 2, f.b), // two rounds
		f.vote(1, msgCommit, 1, f.b), // a PREPARE and a COMMIT of one validator
		f.vote(1, msgCommit, 3, f.a),
		f.vote(2, msgPrepare, 1, f.b), f.vote(3, msgPrepare, 1, f.a), // other validators
	} {
		f.send(m)
	}
	// a message of another height
	f.send(f.sys.signedBy(t, 1, msgPrepare, &istanbul.Subject{View: view(2, 1), Digest: f.a.Hash()}, nil))
	f.send(f.sys.signedBy(t, 1, msgPrepare, &istanbul.Subject{View: view(2, 1), Digest: f.b.Hash()}, nil))
	if got := f.found(); len(got) != 0 {
		t.Fatalf("evidence against a validator which did nothing wrong: %+v", got)
	}
}

func TestNoEvidenceFromANonValidatorOrABadSignature(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	// a key which is not a validator: the two messages are signed, and are not from a validator of the height
	other := newTestSystem(1, 1000)
	f.send(other.signedBy(t, 0, msgPrepare, &istanbul.Subject{View: view(1, 1), Digest: f.a.Hash()}, nil))
	f.send(other.signedBy(t, 0, msgPrepare, &istanbul.Subject{View: view(1, 1), Digest: f.b.Hash()}, nil))
	// a message of validator 1 whose signature was made by validator 2
	forged := func(block *types.Block) []byte {
		enc, _ := Encode(&istanbul.Subject{View: view(1, 1), Digest: block.Hash()})
		m := &message{Code: msgPrepare, Msg: enc, Address: f.sys.backends[1].address, CommittedSeal: []byte{}}
		data, _ := m.PayloadNoSig()
		m.Signature, _ = f.sys.backends[2].Sign(data)
		out, _ := m.Payload()
		return out
	}
	f.send(f.vote(1, msgPrepare, 1, f.a))
	f.send(forged(f.b))
	if got := f.found(); len(got) != 0 {
		t.Fatalf("evidence from a forged or foreign message: %+v", got)
	}
}

func TestEvidenceWindowOfRounds(t *testing.T) {
	f := newEvidenceFixture(t, 4) // round 1
	for _, round := range []int64{1 + evidenceRoundsAhead + 1} {
		f.send(f.vote(1, msgPrepare, round, f.a))
		f.send(f.vote(1, msgPrepare, round, f.b))
	}
	if len(f.found()) != 0 {
		t.Fatal("a round above the window was kept")
	}
	if n := len(f.c.watch.seen); n != 0 {
		t.Fatalf("%d entries for rounds above the window", n)
	}
	// the highest round of the window is kept
	f.send(f.vote(1, msgPrepare, 1+evidenceRoundsAhead, f.a))
	f.send(f.vote(1, msgPrepare, 1+evidenceRoundsAhead, f.b))
	if len(f.found()) != 1 {
		t.Fatal("the last round of the window was not watched")
	}
	// the core moves on: what is below the window goes
	f.send(f.vote(2, msgPrepare, 1, f.a))
	f.send(f.vote(2, msgPrepare, 0, f.a))
	if len(f.c.watch.seen) == 0 {
		t.Fatal("nothing was kept")
	}
	f.c.current = newRoundState(view(1, 40), f.c.valSet, nil)
	f.c.pruneWatch()
	for k := range f.c.watch.seen {
		t.Fatalf("an entry of round %d is kept at round 40", k.round)
	}
	if len(f.c.watch.found) != 0 {
		t.Fatal("the marks of old rounds are kept")
	}
}

func TestEvidenceOfTwoProposals(t *testing.T) {
	f := newEvidenceFixture(t, 4) // round 1: its proposer is f.c.valSet.GetProposer()
	proposer := idOf(f, f.c.valSet.GetProposer().Address())
	a, b := makeBlockBy(1, 1, f.sys.backends[proposer].address), makeBlockBy(1, 2, f.sys.backends[proposer].address)
	f.send(f.preprepare(proposer, 1, a))
	f.send(f.preprepare(proposer, 1, a))
	if len(f.found()) != 0 {
		t.Fatal("evidence from one proposal")
	}
	f.send(f.preprepare(proposer, 1, b))
	e := f.one(EvidenceProposal, proposer, 1)
	if e.Digests != [2]common.Hash{a.Hash(), b.Hash()} {
		t.Fatalf("digests %v", e.Digests)
	}
	// the record is the same as what Check gives against the parent of the chain
	if err := e.Check(f.c.valSet, &common.Hash{1}); err == nil {
		t.Fatal("proposals which do not extend the parent of this chain were evidence")
	}
	if err := e.Check(f.c.valSet, nil); err != nil {
		t.Fatalf("without a parent: %v", err)
	}
}

func idOf(f *evidenceFixture, a common.Address) int {
	for i, b := range f.sys.backends {
		if b.address == a {
			return i
		}
	}
	panic("no such validator")
}

func TestNoEvidenceFromProposalsWhichAreNotTheProposersOrNotOfThisChain(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	proposer := idOf(f, f.c.valSet.GetProposer().Address())
	other := (proposer + 1) % 4
	// a validator which is not the proposer of the round
	f.send(f.preprepare(other, 1, makeBlockBy(1, 1, f.sys.backends[other].address)))
	f.send(f.preprepare(other, 1, makeBlockBy(1, 2, f.sys.backends[other].address)))
	// the proposer, with blocks which have another parent (the chain of another network which uses the key)
	foreign := func(salt uint64) *types.Block {
		b := makeBlockBy(1, salt, f.sys.backends[proposer].address)
		h := b.Header()
		h.ParentHash = common.Hash{7}
		return types.NewBlockWithHeader(h)
	}
	f.send(f.preprepare(proposer, 1, foreign(1)))
	f.send(f.preprepare(proposer, 1, foreign(2)))
	if got := f.found(); len(got) != 0 {
		t.Fatalf("evidence from %+v", got)
	}
	if len(f.c.watch.seen) != 0 {
		t.Fatal("a proposal which does not count was kept")
	}
}

// A PRE-PREPARE of a round far above the core, with a justification, takes the core there; the proposer which says
// two things in that round is found, though the first message came when the round was out of the window.
func TestEvidenceOfAProposalOfARoundWhichTheCoreFollows(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	const round = 14 // the core is in round 1: out of the window above (8)
	set := f.c.valSet.Copy()
	set.CalcProposer(common.Address{}, round)
	proposer := idOf(f, set.GetProposer().Address())
	var rcs [][]byte
	for _, id := range []int{0, 1, 2} {
		rcs = append(rcs, f.roundChange(id, round, &roundChangeMsg{}))
	}
	mk := func(salt uint64) []byte {
		return f.sys.signedBy(t, proposer, msgPreprepare, &preprepareMsg{View: view(1, round), Proposal: makeBlockBy(1, salt, f.sys.backends[proposer].address), RoundChanges: rcs}, nil)
	}
	f.send(mk(1))
	if f.c.current.Round().Int64() != round {
		t.Fatalf("the core did not follow the PRE-PREPARE to round %d: it is in %v", round, f.c.current.Round())
	}
	if len(f.found()) != 0 {
		t.Fatal("evidence from one proposal")
	}
	f.send(mk(2))
	e := f.one(EvidenceProposal, proposer, round)
	if err := e.Check(f.c.valSet, nil); err != nil {
		t.Fatal(err)
	}
}

// The PREPARE messages which a ROUND-CHANGE carries as proof are messages of their senders too.
func TestEvidenceFromTheProofOfARoundChange(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	f.send(f.vote(1, msgPrepare, 0, f.b)) // validator 1 prepared b in round 0, as the others see it
	rc := &roundChangeMsg{View: view(1, 1), Prepared: true, PreparedRound: big.NewInt(0), Proposal: f.a, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)}
	if err := f.c.checkPreparedProof(rc); err != nil {
		t.Fatal(err)
	}
	f.one(EvidencePrepare, 1, 0)
}

func TestEvidenceCheckRefusesWhatIsNotEvidence(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	f.send(f.vote(1, msgPrepare, 1, f.a))
	f.send(f.vote(1, msgPrepare, 1, f.b))
	good := f.one(EvidencePrepare, 1, 1)
	zero := genesisHash()
	clone := func(mut func(e *Evidence)) *Evidence {
		e := *good
		mut(&e)
		return &e
	}
	msgs := func(i int, block *types.Block, code uint64, id int, round int64) hexutil.Bytes {
		return f.vote(id, code, round, block)
	}
	for name, e := range map[string]*Evidence{
		"kind":                clone(func(e *Evidence) { e.Kind = EvidenceCommit }),
		"unknown kind":        clone(func(e *Evidence) { e.Kind = "round-change" }),
		"validator":           clone(func(e *Evidence) { e.Validator = f.sys.backends[2].address }),
		"number":              clone(func(e *Evidence) { e.Number = 2 }),
		"round":               clone(func(e *Evidence) { e.Round = 2 }),
		"digest":              clone(func(e *Evidence) { e.Digests[1] = f.a.Hash() }),
		"digests swapped":     clone(func(e *Evidence) { e.Digests[0], e.Digests[1] = e.Digests[1], e.Digests[0] }),
		"same message":        clone(func(e *Evidence) { e.Messages[1], e.Digests[1] = e.Messages[0], e.Digests[0] }),
		"empty":               clone(func(e *Evidence) { e.Messages[1] = nil }),
		"truncated":           clone(func(e *Evidence) { e.Messages[1] = e.Messages[1][:len(e.Messages[1])-3] }),
		"too big":             clone(func(e *Evidence) { e.Messages[1] = make([]byte, maxEvidenceMessage+1) }),
		"another round":       clone(func(e *Evidence) { e.Messages[1] = msgs(1, f.b, msgPrepare, 1, 2) }),
		"another validator":   clone(func(e *Evidence) { e.Messages[1] = msgs(1, f.b, msgPrepare, 2, 1) }),
		"a commit and a prep": clone(func(e *Evidence) { e.Messages[1] = msgs(1, f.b, msgCommit, 1, 1) }),
	} {
		if err := e.Check(f.c.valSet, &zero); err == nil {
			t.Errorf("%s: checked", name)
		}
	}
	if err := good.Check(nil, &zero); err == nil {
		t.Error("checked without validators")
	}
	// validators of another height: the message is signed by a key which is not one of them
	if err := good.Check(newTestValidatorSet(4), &zero); err == nil {
		t.Error("checked against other validators")
	}
	if err := good.Check(f.c.valSet, &zero); err != nil {
		t.Errorf("the good one: %v", err)
	}
}

// The encoding of a record is part of the RPC: it is pinned.
func TestEvidenceJSON(t *testing.T) {
	e := &Evidence{Kind: EvidenceCommit, Number: 7, Round: 2, Validator: common.Address{1}, Digests: [2]common.Hash{{2}, {3}},
		Messages: [2]hexutil.Bytes{{4}, {5, 6}}}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"commit","number":7,"round":2,"validator":"0x0100000000000000000000000000000000000000",` +
		`"digests":["0x0200000000000000000000000000000000000000000000000000000000000000","0x0300000000000000000000000000000000000000000000000000000000000000"],` +
		`"messages":["0x04","0x0506"]}`
	if string(raw) != want {
		t.Fatalf("\n%s\n%s", raw, want)
	}
	var back Evidence
	if err := json.Unmarshal(raw, &back); err != nil || back.Messages[1].String() != "0x0506" {
		t.Fatalf("%v %v", back, err)
	}
}

// ----------------------------------------------------------------------------
// networks

func evidenceOf(sys *testSystem) []*Evidence {
	var all []*Evidence
	for _, b := range sys.backends {
		all = append(all, b.foundEvidence()...)
	}
	return all
}

// Honest validators sign one message of a kind in a round: no evidence while rounds change, proposers are silent and
// heights follow each other.
func TestNoEvidenceInANetworkOfHonestValidators(t *testing.T) {
	sys := newTestSystem(4, 300)
	silent := sys.proposerID(0)
	sys.setDrop(func(from, to int, msg *message) bool { return from == silent && to != silent })
	sys.start(t)
	sys.request(1)
	var others []int
	for i := range sys.backends {
		if i != silent {
			others = append(others, i)
		}
	}
	sys.waitCommits(t, others, 1, 20*time.Second)
	sys.setDrop(nil)
	sys.request(2)
	sys.waitCommits(t, allIDs(4), 2, 20*time.Second)
	time.Sleep(300 * time.Millisecond)
	if got := evidenceOf(sys); len(got) != 0 {
		t.Fatalf("evidence in a network of honest validators: %+v", got)
	}
}

// A validator signs a second PREPARE for another block while the height is open: the others hold both.
func TestEvidenceInANetwork(t *testing.T) {
	sys := newTestSystem(4, 5000)
	// the COMMIT messages are lost: the height stays open with the PREPARE messages of all
	sys.setDrop(func(from, to int, msg *message) bool { return msg.Code == msgCommit })
	sys.start(t)
	sys.request(1)
	// every validator has sent its PREPARE (the messages of the others reach it in any order: a pair is a pair)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && !sys.sentBy(msgPrepare, 4) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sys.sentBy(msgPrepare, 4) {
		t.Fatal("not every validator sent its PREPARE")
	}
	liar := 1
	if sys.proposerID(0) == liar {
		liar = 2
	}
	other := makeSaltedBlock(1, 77)
	sys.deliver(liar, sys.signedBy(t, liar, msgPrepare, &istanbul.Subject{View: view(1, 0), Digest: other.Hash()}, nil))
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && len(evidenceOf(sys)) < 4 {
		time.Sleep(20 * time.Millisecond)
	}
	got := evidenceOf(sys)
	if len(got) != 4 { // every validator, the liar too: its own messages come back to it
		t.Fatalf("%d records, want 4: %+v", len(got), got)
	}
	for _, e := range got {
		if e.Kind != EvidencePrepare || e.Validator != sys.backends[liar].address || e.Round != 0 {
			t.Fatalf("%+v", e)
		}
		if err := e.Check(sys.backends[0].vset, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// watchPreprepare is called after the handler checked the proposer, and is not trusted to: a message of another validator,
// a round which is not the one of the core, a proposal of another chain and a block of another height are not kept.
// Looking at the proposer of a round which is not the current one must leave the proposer of the current round as it is.
func TestWatchPreprepareChecksWhatItIsGiven(t *testing.T) {
	f := newEvidenceFixture(t, 4) // round 1
	cur := f.c.valSet.GetProposer().Address()
	curID := idOf(f, cur)
	set := f.c.valSet.Copy()
	set.CalcProposer(common.Address{}, 3)
	p3 := idOf(f, set.GetProposer().Address())
	give := func(from int, round int64, block *types.Block) {
		raw := f.sys.signedBy(t, from, msgPreprepare, &preprepareMsg{View: view(1, round), Proposal: block}, nil)
		m := new(message)
		if err := m.FromPayload(raw, f.c.validateFn); err != nil {
			t.Fatal(err)
		}
		var pre *preprepareMsg
		if err := m.Decode(&pre); err != nil {
			t.Fatal(err)
		}
		f.c.watchPreprepare(m, pre)
	}
	blockOf := func(id int, salt uint64) *types.Block { return makeBlockBy(1, salt, f.sys.backends[id].address) }
	// a validator which is not the proposer of the round
	notCur := (curID + 1) % 4
	give(notCur, 1, blockOf(notCur, 1))
	give(notCur, 1, blockOf(notCur, 2))
	// the proposer of round 3 while the core is in round 1: the handler refuses it before (checkMessage) or follows it first
	give(p3, 3, blockOf(p3, 1))
	give(p3, 3, blockOf(p3, 2))
	// the proposer of this round, with a message of another round
	give(curID, 3, blockOf(curID, 5))
	give(curID, 0, blockOf(curID, 6))
	if len(f.c.watch.seen) != 0 || len(f.found()) != 0 {
		t.Fatal("a PRE-PREPARE which is not of the proposer of the round the core is in was kept")
	}
	if f.c.valSet.GetProposer().Address() != cur {
		t.Fatal("the proposer of the current round was changed by a look at another round")
	}
	// a block of another height: a message the handler refuses later, and which must not take the place of the round
	wrong := makeBlockBy(2, 1, cur)
	give(curID, 1, wrong)
	if len(f.c.watch.seen) != 0 {
		t.Fatal("a block of another height was kept")
	}
	give(curID, 1, blockOf(curID, 1))
	if len(f.c.watch.seen) != 1 {
		t.Fatal("the PRE-PREPARE of the proposer of the round was not kept")
	}
}

// A proposer which sends a first message that the handler refuses (a block of another height) and then two blocks to
// the others was found: the first message did not take the place of the round.
func TestAProposerCannotBurnTheRoundWithAMessageWhichIsNoEvidence(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	proposer := idOf(f, f.c.valSet.GetProposer().Address())
	addr := f.sys.backends[proposer].address
	send := func(block *types.Block) {
		f.send(f.sys.signedBy(t, proposer, msgPreprepare, &preprepareMsg{View: view(1, 1), Proposal: block}, nil))
	}
	send(makeBlockBy(7, 1, addr)) // the number of the block is not the height
	send(makeBlockBy(1, 1, addr))
	send(makeBlockBy(1, 2, addr))
	f.one(EvidenceProposal, proposer, 1)
}

// A validator which signs a pair in every round of the window costs the node a few records, not one for each.
func TestFewRecordsOfOneValidatorAtAHeight(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	for round := int64(0); round <= 1+evidenceRoundsAhead; round++ {
		f.send(f.vote(1, msgPrepare, round, f.a))
		f.send(f.vote(1, msgPrepare, round, f.b))
		f.send(f.vote(1, msgCommit, round, f.a))
		f.send(f.vote(1, msgCommit, round, f.b))
	}
	got := f.found()
	if len(got) != 2*maxFoundPerSender {
		t.Fatalf("%d records of one validator at one height, %d of each kind", len(got), maxFoundPerSender)
	}
	// and the next height starts again
	f.c.watch = newWatch(2, genesisHash())
	f.c.current = newRoundState(view(2, 1), f.c.valSet, nil)
	for _, m := range [][]byte{
		f.sys.signedBy(t, 1, msgPrepare, &istanbul.Subject{View: view(2, 1), Digest: f.a.Hash()}, nil),
		f.sys.signedBy(t, 1, msgPrepare, &istanbul.Subject{View: view(2, 1), Digest: f.b.Hash()}, nil),
	} {
		f.send(m)
	}
	if len(f.found()) != 2*maxFoundPerSender+1 {
		t.Fatalf("%d records after the next height", len(f.found()))
	}
}

// A signature can be written in two ways (the other value of s): the two messages say the same, and are no evidence.
func TestTheSameVoteWithAnotherSignatureIsNoEvidence(t *testing.T) {
	f := newEvidenceFixture(t, 4)
	raw := f.vote(1, msgPrepare, 1, f.a)
	m := new(message)
	if err := rlpDecode(raw, m); err != nil {
		t.Fatal(err)
	}
	n := new(big.Int).SetBytes(common.Hex2Bytes("fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141"))
	s := new(big.Int).SetBytes(m.Signature[32:64])
	copy(m.Signature[32:64], common.LeftPadBytes(new(big.Int).Sub(n, s).Bytes(), 32))
	m.Signature[64] ^= 1
	variant, err := m.Payload()
	if err != nil {
		t.Fatal(err)
	}
	if string(variant) == string(raw) {
		t.Fatal("the variant is the same message")
	}
	f.send(raw)
	f.send(variant)
	if len(f.found()) != 0 {
		t.Fatal("evidence from one vote written two ways")
	}
	// and Check refuses a record made of the two
	e := &Evidence{Kind: EvidencePrepare, Number: 1, Round: 1, Validator: f.sys.backends[1].address,
		Digests: [2]common.Hash{f.a.Hash(), f.b.Hash()}, Messages: [2]hexutil.Bytes{raw, variant}}
	if err := e.Check(f.c.valSet, nil); err == nil {
		t.Fatal("two ways of writing one vote checked as evidence")
	}
	e.Digests[1] = f.a.Hash()
	if err := e.Check(f.c.valSet, nil); err == nil {
		t.Fatal("two ways of writing one vote checked as evidence (equal digests)")
	}
}

// Check takes bytes from the network (the RPC checkEvidence and the messages): it never panics, and what it accepts
// holds what a record says.
func FuzzEvidenceCheck(f *testing.F) {
	sys := newTestSystem(4, 1000)
	set := sys.backends[0].vset
	blockA, blockB := makeBlockBy(1, 1, sys.backends[0].address), makeBlockBy(1, 2, sys.backends[0].address)
	sign := func(i int, code uint64, payload interface{}, seal []byte) []byte {
		enc, _ := Encode(payload)
		m := &message{Code: code, Msg: enc, Address: sys.backends[i].address, CommittedSeal: seal}
		if m.CommittedSeal == nil {
			m.CommittedSeal = []byte{}
		}
		data, _ := m.PayloadNoSig()
		m.Signature, _ = sys.backends[i].Sign(data)
		out, _ := m.Payload()
		return out
	}
	v1a := sign(1, msgPrepare, &istanbul.Subject{View: view(1, 1), Digest: blockA.Hash()}, nil)
	v1b := sign(1, msgPrepare, &istanbul.Subject{View: view(1, 1), Digest: blockB.Hash()}, nil)
	p0a := sign(0, msgPreprepare, &preprepareMsg{View: view(1, 0), Proposal: blockA}, nil)
	p0b := sign(0, msgPreprepare, &preprepareMsg{View: view(1, 0), Proposal: blockB}, nil)
	f.Add(uint8(1), uint64(1), uint64(1), 1, v1a, v1b)
	f.Add(uint8(0), uint64(1), uint64(0), 0, p0a, p0b)
	f.Add(uint8(2), uint64(1), uint64(1), 1, v1a, v1a)
	f.Fuzz(func(t *testing.T, kind uint8, number, round uint64, validator int, m0, m1 []byte) {
		kinds := []string{EvidenceProposal, EvidencePrepare, EvidenceCommit, "x"}
		e := &Evidence{Kind: kinds[int(kind)%4], Number: number, Round: round, Messages: [2]hexutil.Bytes{m0, m1}}
		e.Validator = sys.backends[((validator%4)+4)%4].address
		for i, m := range e.Messages {
			if p, err := readSigned(m, set); err == nil {
				e.Digests[i] = p.digest
			}
		}
		if err := e.Check(set, nil); err != nil {
			return
		}
		// accepted: both are signed messages of the validator, of the kind, of the height and round, about two blocks
		for i := range e.Messages {
			p, err := readSigned(e.Messages[i], set)
			if err != nil || p.msg.Address != e.Validator || p.digest != e.Digests[i] ||
				p.view.Sequence.Uint64() != e.Number || p.view.Round.Uint64() != e.Round {
				t.Fatalf("accepted a record which does not say what it claims: %v", err)
			}
		}
		if e.Digests[0] == e.Digests[1] || string(m0) == string(m1) {
			t.Fatal("accepted two messages about one block")
		}
	})
}
