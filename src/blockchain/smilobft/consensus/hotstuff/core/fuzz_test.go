package core

import (
	"crypto/ecdsa"
	"math/big"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Fuzz tests of what the core takes from the network. A plain `go test` runs the seeds; `go test -fuzz=FuzzHandleMessages`
// searches.

// fuzzMsg is a message of a sequence which the fuzz test plays: the code, the body of the message and its committed seal
// (the signature of a vote), and the validator which signs the message: the signature of the envelope is valid, so that the
// bodies reach the handlers.
type fuzzMsg struct {
	Code uint64
	From uint8
	Body []byte
	Seal []byte
}

const (
	fuzzValidators = 4
	fuzzMaxMsgs    = 12
)

func fuzzKey(i int) *ecdsa.PrivateKey {
	key, err := crypto.ToECDSA(common.LeftPadBytes([]byte{byte(i + 1)}, 32))
	if err != nil {
		panic(err)
	}
	return key
}

// wire is the payload of a message which validator from signs.
func (f *fixture) wire(m fuzzMsg) []byte {
	b := f.sys.backends[int(m.From)%fuzzValidators]
	seal := m.Seal
	if seal == nil {
		seal = []byte{}
	}
	msg := &message{Code: m.Code, Msg: m.Body, Address: b.address, CommittedSeal: seal}
	data, err := msg.PayloadNoSig()
	if err != nil {
		panic(err)
	}
	if msg.Signature, err = b.Sign(data); err != nil {
		panic(err)
	}
	out, err := msg.Payload()
	if err != nil {
		panic(err)
	}
	return out
}

func (f *fixture) body(v interface{}) []byte {
	enc, err := Encode(v)
	if err != nil {
		panic(err)
	}
	return enc
}

func fuzzSeeds(t testing.TB) [][]fuzzMsg {
	f := newFixtureKeys(t, fuzzValidators, 0, fuzzKey)
	leader := f.leader()
	b := f.block(leader, 1)
	other := f.block(leader, 2)
	justify := f.qc(phasePrepare, 0, b, 0, 1, 2)
	propose := fuzzMsg{Code: msgPropose, From: uint8(leader), Body: f.body(&proposeMsg{View: view(1, 0), Proposal: b})}
	second := fuzzMsg{Code: msgPropose, From: uint8(leader), Body: f.body(&proposeMsg{View: view(1, 0), Proposal: other})}
	vote := func(from int, phase uint64, v int64, blk *types.Block) fuzzMsg {
		return fuzzMsg{Code: msgVote, From: uint8(from), Body: f.body(&voteMsg{Phase: phase, View: view(1, v), Digest: blk.Hash()}), Seal: f.sig(from, phase, v, blk)}
	}
	qcOf := func(phase uint64, v int64, blk *types.Block) fuzzMsg {
		return fuzzMsg{Code: msgQC, From: uint8(leader), Body: f.body(&qcMsg{QC: f.qc(phase, v, blk, 0, 1, 2)})}
	}
	timeout := func(from int, v int64) fuzzMsg {
		return fuzzMsg{Code: msgTimeout, From: uint8(from), Body: f.body(&timeoutMsg{View: view(1, v)})}
	}
	newView := func(from int, v int64, high *qc, blk *types.Block) fuzzMsg {
		m := &newViewMsg{View: view(1, v)}
		if high != nil {
			m.HighQC = []*qc{high}
			enc, _ := rlp.EncodeToBytes(blk)
			m.Block = enc
		}
		return fuzzMsg{Code: msgNewView, From: uint8(from), Body: f.body(m)}
	}
	return [][]fuzzMsg{
		{propose},
		{propose, second}, // the leader proposes two blocks in a view
		{propose, vote(1, phasePrepare, 0, b), vote(2, phasePrepare, 0, b), vote(3, phasePrepare, 0, b)},
		{propose, qcOf(phasePrepare, 0, b), qcOf(phasePreCommit, 0, b), qcOf(phaseCommit, 0, b)},
		{vote(1, phasePrepare, 0, b), vote(1, phasePrepare, 0, other), vote(2, phasePreCommit, 0, b)},
		{timeout(1, 5), timeout(2, 6), timeout(3, 7)},
		{newView(1, 1, justify, b), newView(2, 1, nil, nil), newView(3, 1, justify, b)},
		{propose, newView(1, 1, justify, b), {Code: msgPropose, From: uint8(leader), Body: f.body(&proposeMsg{View: view(1, 1), Proposal: other, Justify: []*qc{justify}})}},
	}
}

// recorder keeps what validator 0 sends: its votes.
type voteLog struct {
	mu    sync.Mutex
	votes []voteMsg
}

func (l *voteLog) drop(from, to int, msg *message) bool {
	if from == 0 && msg.Code == msgVote {
		var v voteMsg
		if rlp.DecodeBytes(msg.Msg, &v) == nil {
			l.mu.Lock()
			l.votes = append(l.votes, v)
			l.mu.Unlock()
		}
	}
	return true
}

func FuzzHandleMessages(f *testing.F) {
	for _, seq := range fuzzSeeds(f) {
		encoded, err := rlp.EncodeToBytes(seq)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(encoded)
	}
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, input []byte) {
		var seq []fuzzMsg
		if rlp.DecodeBytes(input, &seq) != nil {
			return
		}
		if len(seq) > fuzzMaxMsgs {
			seq = seq[:fuzzMaxMsgs]
		}
		fx := newFixtureKeys(t, fuzzValidators, 0, fuzzKey)
		log := new(voteLog)
		fx.sys.setDrop(log.drop)
		height, round := big.NewInt(1), big.NewInt(0)
		for i, m := range seq {
			// an error, or taken: it does not panic
			_, _ = fx.c.handleMsg(fx.wire(m))
			if fx.c.current == nil {
				continue
			}
			h, r := fx.c.current.Sequence(), fx.c.current.Round()
			if h.Cmp(height) < 0 || h.Cmp(height) == 0 && r.Cmp(round) < 0 {
				t.Fatalf("message %d: the view went from (%v, %v) back to (%v, %v)", i, height, round, h, r)
			}
			height, round = new(big.Int).Set(h), new(big.Int).Set(r)
		}
		log.mu.Lock()
		defer log.mu.Unlock()
		voted := map[[3]uint64]common.Hash{}
		for _, v := range log.votes {
			if v.View == nil || v.View.Sequence == nil || v.View.Round == nil {
				t.Fatal("a vote without a view")
			}
			key := [3]uint64{v.View.Sequence.Uint64(), v.View.Round.Uint64(), v.Phase}
			if h, ok := voted[key]; ok && h != v.Digest {
				t.Fatalf("two votes in height %d view %d phase %d: %x and %x", key[0], key[1], key[2], h, v.Digest)
			}
			voted[key] = v.Digest
		}
	})
}

// The seeds are accepted messages, or the fuzz test would fuzz the refusals only: the proposal is voted for, the votes make
// the QC, and the timeouts move the view.
func TestFuzzSeedsAreAccepted(t *testing.T) {
	seeds := fuzzSeeds(t)

	// a validator which is not the leader votes for the proposal of the view
	fx := newFixtureKeys(t, fuzzValidators, 0, fuzzKey)
	if fx.leader() == 0 {
		t.Skip("validator 0 leads the view: its proposal is not an input")
	}
	log := new(voteLog)
	fx.sys.setDrop(log.drop)
	if _, err := fx.c.handleMsg(fx.wire(seeds[0][0])); err != nil {
		t.Fatalf("the proposal of the leader: %v", err)
	}
	if len(log.votes) != 1 || log.votes[0].Phase != phasePrepare {
		t.Fatalf("%d votes for a proposal: %+v", len(log.votes), log.votes)
	}

	// F+1 validators in views above ours move us to the highest view F+1 of them have reached: of 5, 6 and 7 that is 6
	fx = newFixtureKeys(t, fuzzValidators, 0, fuzzKey)
	for _, m := range seeds[5] {
		_, _ = fx.c.handleMsg(fx.wire(m))
	}
	if r := fx.c.current.Round().Uint64(); r != 6 {
		t.Fatalf("view %d after the timeouts of the views 5, 6 and 7, want 6", r)
	}
}
