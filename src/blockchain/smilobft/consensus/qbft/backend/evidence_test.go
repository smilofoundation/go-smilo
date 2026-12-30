package backend

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
)

// A signed message of the engine, made here the way the core makes it (the wire format is part of the protocol): code
// 1 is a PREPARE, 2 a COMMIT.
func signedVote(t *testing.T, key *ecdsa.PrivateKey, code uint64, round int64, digest common.Hash) hexutil.Bytes {
	return signedVoteAt(t, key, 1, code, round, digest)
}

func signedVoteAt(t *testing.T, key *ecdsa.PrivateKey, number int64, code uint64, round int64, digest common.Hash) hexutil.Bytes {
	t.Helper()
	msg, err := rlp.EncodeToBytes(&istanbul.Subject{View: &istanbul.View{Sequence: big.NewInt(number), Round: big.NewInt(round)}, Digest: digest})
	if err != nil {
		t.Fatal(err)
	}
	seal := []byte{}
	if code == 2 {
		seal = make([]byte, 65)
	}
	addr := crypto.PubkeyToAddress(key.PublicKey)
	data, _ := rlp.EncodeToBytes([]interface{}{code, msg, addr, []byte{}, seal})
	sig, err := crypto.Sign(crypto.Keccak256(data), key)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := rlp.EncodeToBytes([]interface{}{code, msg, addr, sig, seal})
	return out
}

func voteEvidence(t *testing.T, key *ecdsa.PrivateKey, code uint64, round int64) *qbftCore.Evidence {
	t.Helper()
	a, b := common.Hash{1}, common.Hash{2}
	kind := qbftCore.EvidencePrepare
	if code == 2 {
		kind = qbftCore.EvidenceCommit
	}
	return &qbftCore.Evidence{Kind: kind, Number: 1, Round: uint64(round), Validator: crypto.PubkeyToAddress(key.PublicKey),
		Digests:  [2]common.Hash{a, b},
		Messages: [2]hexutil.Bytes{signedVote(t, key, code, round, a), signedVote(t, key, code, round, b)}}
}

func TestEvidenceIsCheckedStoredAndServed(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: c.chain, qbft: c.engine}
	if got, err := api.GetEvidence(); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("a node which saw nothing: %v %v", got, err)
	}
	e := voteEvidence(t, c.keys[1], 1, 0)
	if err := api.CheckEvidence(e); err != nil {
		t.Fatalf("good evidence: %v", err)
	}
	if got, _ := api.GetEvidence(); len(got) != 0 {
		t.Fatal("checkEvidence kept the record")
	}
	c.engine.Evidence(e)
	c.engine.Evidence(voteEvidence(t, c.keys[1], 1, 0)) // the same record again, the signatures are the same
	c.engine.evidenceWork.Wait()
	got, err := api.GetEvidence()
	if err != nil || len(got) != 1 {
		t.Fatalf("%d records: %v", len(got), err)
	}
	if got[0].Kind != qbftCore.EvidencePrepare || got[0].Validator != c.addrs[1] || got[0].Size != e.Size() || got[0].Digests != e.Digests {
		t.Fatalf("%+v", got[0])
	}
	full, err := api.GetEvidenceById(got[0].ID)
	if err != nil || full.Check(c.engine.Validators(1), nil) != nil || full.Messages[0].String() != e.Messages[0].String() {
		t.Fatalf("the record by its id: %+v %v", full, err)
	}
	if _, err := api.GetEvidenceById("nothing"); err == nil {
		t.Fatal("a record which is not there")
	}
	// the other kind and another validator
	c.engine.Evidence(voteEvidence(t, c.keys[1], 2, 0))
	c.engine.Evidence(voteEvidence(t, c.keys[2], 1, 3))
	c.engine.evidenceWork.Wait()
	if got, _ := api.GetEvidence(); len(got) != 3 {
		t.Fatalf("%d records, want 3", len(got))
	}
	// and it is still there in a node which starts again on the same database
	other, err := New(c.genesis.Config.QBFT, c.keys[0], c.engine.db, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if idx, err := other.readEvidenceIndex(); err != nil || len(idx) != 3 {
		t.Fatalf("after a restart: %d %v", len(idx), err)
	}
}

func TestEvidenceWhichDoesNotCheckIsNotKept(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: c.chain, qbft: c.engine}
	outsider, _ := crypto.GenerateKey()
	good := voteEvidence(t, c.keys[1], 1, 0)
	for name, e := range map[string]*qbftCore.Evidence{
		"not a validator":   voteEvidence(t, outsider, 1, 0),
		"a height ahead":    func() *qbftCore.Evidence { x := *good; x.Number = 2; return &x }(),
		"height zero":       func() *qbftCore.Evidence { x := *good; x.Number = 0; return &x }(),
		"same digests":      func() *qbftCore.Evidence { x := *good; x.Digests[1] = x.Digests[0]; return &x }(),
		"another kind":      func() *qbftCore.Evidence { x := *good; x.Kind = qbftCore.EvidenceProposal; return &x }(),
		"nothing":           nil,
		"empty message":     func() *qbftCore.Evidence { x := *good; x.Messages[1] = nil; return &x }(),
		"swapped validator": func() *qbftCore.Evidence { x := *good; x.Validator = c.addrs[2]; return &x }(),
	} {
		if err := api.CheckEvidence(e); err == nil {
			t.Errorf("%s: checked", name)
		}
		c.engine.Evidence(e)
	}
	c.engine.evidenceWork.Wait()
	if got, _ := api.GetEvidence(); len(got) != 0 {
		t.Fatalf("%d records of evidence which does not check: %+v", len(got), got)
	}
}

func summary(kind string, number uint64, v byte, size int) EvidenceSummary {
	e := &qbftCore.Evidence{Kind: kind, Number: number, Validator: common.Address{v}, Messages: [2]hexutil.Bytes{make([]byte, size), nil}}
	return summaryOf(e)
}

func countOf(index []EvidenceSummary, kind string, v byte) (n int) {
	for _, s := range index {
		if s.Kind == kind && (v == 0 || s.Validator == (common.Address{v})) {
			n++
		}
	}
	return n
}

// What a validator may hold of a kind, and what a validator which signs a lot can push out.
func TestEvidenceBudgets(t *testing.T) {
	// one validator, many records of a kind: its share
	var index []EvidenceSummary
	for i := 1; i <= 30; i++ {
		index = append(index, summary(qbftCore.EvidencePrepare, uint64(i), 1, 200))
		index, _ = trimEvidence(index, qbftCore.EvidencePrepare)
	}
	if n := countOf(index, qbftCore.EvidencePrepare, 1); n != maxVotePerValidator {
		t.Fatalf("a validator holds %d records of a kind, its share is %d", n, maxVotePerValidator)
	}
	if index[0].Number != uint64(30-maxVotePerValidator+1) {
		t.Fatalf("the oldest ones go: the first is of height %d", index[0].Number)
	}

	// many validators fill the kind; one which signs most loses first, and the newest record stays
	index = nil
	var dropped []EvidenceSummary
	for v := byte(1); v <= 40; v++ {
		for i := 0; i < maxVotePerValidator && len(index) < maxVoteEvidence; i++ {
			index = append(index, summary(qbftCore.EvidenceCommit, uint64(v)*100+uint64(i), v, 200))
		}
	}
	if len(index) != maxVoteEvidence {
		t.Fatalf("%d", len(index))
	}
	// a quiet validator (41) has one record: the next arrival is a record of validator 2 (8 already)
	index = append(index, summary(qbftCore.EvidenceCommit, 9999, 41, 200))
	index, dropped = trimEvidence(index, qbftCore.EvidenceCommit)
	if len(index) != maxVoteEvidence || len(dropped) != 1 {
		t.Fatalf("%d kept, %d dropped", len(index), len(dropped))
	}
	if index[len(index)-1].Number != 9999 {
		t.Fatal("the newest record was dropped")
	}
	if dropped[0].Validator != (common.Address{1}) { // the first of the fullest (all have 8: the oldest of them)
		t.Fatalf("dropped a record of %v", dropped[0].Validator)
	}
	// a flood of one validator cannot take the room of the others: 100 records of validator 50 leave 8 of its own
	for i := 0; i < 100; i++ {
		index = append(index, summary(qbftCore.EvidenceCommit, uint64(20000+i), 50, 200))
		index, _ = trimEvidence(index, qbftCore.EvidenceCommit)
	}
	if n := countOf(index, qbftCore.EvidenceCommit, 50); n != maxVotePerValidator {
		t.Fatalf("a flood left %d records of one validator", n)
	}
	if n := countOf(index, qbftCore.EvidenceCommit, 0); n != maxVoteEvidence {
		t.Fatalf("%d commits", n)
	}
	// the budgets are by kind: proposals, which are big, do not push out the small ones, and the other way round
	index = append(index, summary(qbftCore.EvidencePrepare, 1, 7, 200))
	for i := 0; i < 20; i++ {
		index = append(index, summary(qbftCore.EvidenceProposal, uint64(i), byte(100+i), 20<<20))
		index, _ = trimEvidence(index, qbftCore.EvidenceProposal)
	}
	if n := countOf(index, qbftCore.EvidencePrepare, 0); n != 1 {
		t.Fatalf("proposals pushed out a prepare record: %d", n)
	}
	if n := countOf(index, qbftCore.EvidenceProposal, 0); n > maxProposalEvidenceBytes/(20<<20) || n < 1 {
		t.Fatalf("%d proposal records of 20 MiB within %d bytes", n, maxProposalEvidenceBytes)
	}
	if n := countOf(index, qbftCore.EvidenceCommit, 0); n != maxVoteEvidence {
		t.Fatalf("proposals pushed out commits: %d", n)
	}
	// a validator keeps two proposals
	index = nil
	for i := 0; i < 5; i++ {
		index = append(index, summary(qbftCore.EvidenceProposal, uint64(i), 3, 1000))
		index, _ = trimEvidence(index, qbftCore.EvidenceProposal)
	}
	if n := countOf(index, qbftCore.EvidenceProposal, 3); n != maxProposalPerValidator {
		t.Fatalf("%d proposal records of one validator", n)
	}
}

// What is dropped from the index is removed from the database too.
func TestDroppedEvidenceIsRemoved(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: c.chain, qbft: c.engine}
	var first string
	for round := int64(0); round < int64(maxVotePerValidator)+3; round++ {
		c.engine.Evidence(voteEvidence(t, c.keys[1], 1, round))
		c.engine.evidenceWork.Wait()
		if round == 0 {
			idx, _ := api.GetEvidence()
			first = idx[0].ID
		}
	}
	idx, _ := api.GetEvidence()
	if len(idx) != maxVotePerValidator {
		t.Fatalf("%d records", len(idx))
	}
	if ok, _ := c.engine.db.Has(append(append([]byte{}, evidencePrefix...), first...)); ok {
		t.Fatal("the oldest record is in the database after it left the index")
	}
	for _, s := range idx {
		if ok, _ := c.engine.db.Has(append(append([]byte{}, evidencePrefix...), s.ID...)); !ok {
			t.Fatalf("%s is in the index and not in the database", s.ID)
		}
	}
}

// What waits to be checked and written is bounded: a record which does not fit is dropped.
func TestEvidenceQueueIsBounded(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: c.chain, qbft: c.engine}
	c.engine.evidenceQueueMu.Lock()
	c.engine.evidenceQueueBytes = maxEvidenceQueueBytes - 10 // 10 bytes of room
	c.engine.evidenceQueueMu.Unlock()
	c.engine.Evidence(voteEvidence(t, c.keys[1], 1, 0))
	c.engine.evidenceWork.Wait()
	if got, _ := api.GetEvidence(); len(got) != 0 {
		t.Fatal("a record was taken with no room in the queue")
	}
	c.engine.evidenceQueueMu.Lock()
	c.engine.evidenceQueueBytes = 0
	c.engine.evidenceQueueMu.Unlock()
	c.engine.Evidence(voteEvidence(t, c.keys[1], 1, 0))
	c.engine.evidenceWork.Wait()
	if got, _ := api.GetEvidence(); len(got) != 1 {
		t.Fatalf("%d records with room in the queue", len(got))
	}
	c.engine.evidenceQueueMu.Lock()
	left := c.engine.evidenceQueueBytes
	c.engine.evidenceQueueMu.Unlock()
	if left != 0 {
		t.Fatalf("%d bytes still counted after the worker ended", left)
	}
}

// An index which cannot be read is started again, and the records it named do not stay for good.
func TestUnreadableEvidenceIndexIsStartedAgain(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: c.chain, qbft: c.engine}
	c.engine.Evidence(voteEvidence(t, c.keys[1], 1, 0))
	c.engine.evidenceWork.Wait()
	idx, _ := api.GetEvidence()
	if len(idx) != 1 {
		t.Fatal("no record")
	}
	old := append(append([]byte{}, evidencePrefix...), idx[0].ID...)
	if err := c.engine.db.Put(evidenceIndexKey, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if _, err := api.GetEvidence(); err == nil {
		t.Fatal("an index which is no json was read")
	}
	c.engine.Evidence(voteEvidence(t, c.keys[2], 1, 1))
	c.engine.evidenceWork.Wait()
	idx, err := api.GetEvidence()
	if err != nil || len(idx) != 1 || idx[0].Validator != c.addrs[2] {
		t.Fatalf("%+v %v", idx, err)
	}
	if ok, _ := c.engine.db.Has(old); ok {
		t.Fatal("the record of the index which was lost is still in the database")
	}
}
