package chainedhotstuff

import (
	"crypto/ecdsa"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Fuzz tests of what the core takes from the network. A plain `go test` runs the seeds; `go test -fuzz=FuzzMessages` searches.

// fuzzMsg is one message of a sequence which the fuzz test plays: the code and the data of the envelope, and the validator
// which sent it (the network says who sent a message, it is not in it).
type fuzzMsg struct {
	Code uint8
	From uint8
	Data []byte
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

func (s *scene) wire(from int, code uint8, v interface{}) fuzzMsg {
	data, err := rlp.EncodeToBytes(v)
	if err != nil {
		panic(err)
	}
	return fuzzMsg{Code: code, From: uint8(from), Data: data}
}

// fuzzSeeds are sequences of real messages of a four validator network: the proposals of a chain, votes, timeouts, a TC, and
// the exchange of a missing block.
func fuzzSeeds(t testing.TB) [][]fuzzMsg {
	s := newSceneKeys(t, fuzzValidators, fuzzKey)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	qc1 := s.qc(b1, 1, q...)
	b2 := s.block(b1, 2, qc1, nil)
	qc2 := s.qc(b2, 2, q...)
	b3 := s.block(b2, 3, qc2, nil)
	tc3 := s.tc(3, qc2, map[int]uint64{1: 2, 2: 2, 3: 2})
	b4 := s.block(b2, 4, qc2, tc3)
	vote := func(i int, round uint64, b *types.Block) *voteMsg {
		sig, err := crypto.Sign(types.JolteonVoteHash(round, b.Hash()).Bytes(), s.h.hosts[i].key)
		if err != nil {
			panic(err)
		}
		return &voteMsg{Round: round, Hash: b.Hash(), Sig: sig}
	}
	leaderOf := func(round uint64) int { return s.index(types.ChainedHotStuffLeader(s.h.addrs, round)) }
	b1b := s.reblock(b1, b1.Time()+1) // the leader of round 1 proposes a second block in it
	return [][]fuzzMsg{
		{s.wire(leaderOf(1), msgProposal, b1)},
		{s.wire(leaderOf(1), msgProposal, b1), s.wire(leaderOf(1), msgProposal, b1b)},
		{s.wire(leaderOf(1), msgProposal, b1), s.wire(leaderOf(2), msgProposal, b2), s.wire(leaderOf(3), msgProposal, b3)},
		{s.wire(leaderOf(1), msgProposal, b1), s.wire(leaderOf(2), msgProposal, b2), s.wire(leaderOf(4), msgProposal, b4)},
		{s.wire(3, msgProposal, b3), s.wire(1, msgGetBlock, b2.Hash()), s.wire(1, msgBlock, b2)},
		{s.wire(1, msgVote, vote(1, 1, b1)), s.wire(2, msgVote, vote(2, 1, b1)), s.wire(3, msgVote, vote(3, 1, b1))},
		{s.wire(1, msgTimeout, s.timeoutOf(1, 1, s.qc(s.h.genesis, 0))), s.wire(2, msgTimeout, s.timeoutOf(2, 1, s.qc(s.h.genesis, 0))),
			s.wire(3, msgTimeout, s.timeoutOf(3, 1, s.qc(s.h.genesis, 0)))},
		{s.wire(1, msgTimeout, s.timeoutOf(1, 3, qc2)), s.wire(2, msgTimeout, s.timeoutOf(2, 3, qc2)), s.wire(3, msgTimeout, s.timeoutOf(3, 3, qc2))},
	}
}

func FuzzMessages(f *testing.F) {
	for _, seq := range fuzzSeeds(f) {
		encoded, err := rlp.EncodeToBytes(seq)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(encoded)
	}
	f.Add([]byte{})
	f.Add([]byte{0xc0})
	f.Fuzz(func(t *testing.T, input []byte) {
		var seq []fuzzMsg
		if rlp.DecodeBytes(input, &seq) != nil {
			return
		}
		if len(seq) > fuzzMaxMsgs {
			seq = seq[:fuzzMaxMsgs]
		}
		s := newSceneKeys(t, fuzzValidators, fuzzKey)
		round := s.round()
		for i, m := range seq {
			env, err := rlp.EncodeToBytes(&envelope{Code: m.Code, Data: m.Data})
			if err != nil {
				t.Fatal(err)
			}
			// whatever the message is, the core answers with an error or takes it: it does not panic, and it does not go back
			_ = s.c.HandleMessage(s.h.addrs[int(m.From)%fuzzValidators], env)
			if now := s.round(); now < round {
				t.Fatalf("message %d: the round went from %d back to %d", i, round, now)
			} else {
				round = now
			}
		}
		checkNoUnsafeVote(t, s)
	})
}

// checkNoUnsafeVote is the safety rule of the validator over what it sent: one vote in a round, and none in a round it
// had timed out in.
func checkNoUnsafeVote(t *testing.T, s *scene) {
	t.Helper()
	s.rec.mu2.Lock()
	sentOut := append([]sent{}, s.rec.sent...)
	s.rec.mu2.Unlock()
	voted := map[uint64]common.Hash{}
	var timedOut uint64
	for _, m := range sentOut {
		switch m.code {
		case msgVote:
			var v voteMsg
			if err := rlp.DecodeBytes(m.raw, &v); err != nil {
				t.Fatalf("a vote which does not decode: %v", err)
			}
			if h, ok := voted[v.Round]; ok && h != v.Hash {
				t.Fatalf("two votes in round %d: %x and %x", v.Round, h, v.Hash)
			}
			if v.Round <= timedOut {
				t.Fatalf("a vote in round %d after a timeout of round %d", v.Round, timedOut)
			}
			voted[v.Round] = v.Hash
		case msgTimeout:
			var tm timeoutMsg
			if err := rlp.DecodeBytes(m.raw, &tm); err != nil {
				t.Fatalf("a timeout which does not decode: %v", err)
			}
			if tm.Round > timedOut {
				timedOut = tm.Round
			}
		}
	}
}

// The seeds are what they say: the core takes the chain and votes for it, or the fuzz test would be fuzzing the refusals only.
func TestFuzzSeedsAreAccepted(t *testing.T) {
	seeds := fuzzSeeds(t)
	s := newSceneKeys(t, fuzzValidators, fuzzKey)
	for _, m := range seeds[2] {
		env, _ := rlp.EncodeToBytes(&envelope{Code: m.Code, Data: m.Data})
		if err := s.c.HandleMessage(s.h.addrs[int(m.From)], env); err != nil {
			t.Fatal(err)
		}
	}
	if votes := s.votes(); len(votes) != 3 {
		t.Fatalf("%d votes for a chain of three proposals", len(votes))
	}
	if r := s.round(); r != 3 {
		t.Fatalf("round %d after three proposals", r)
	}
	// the timeouts of the last seed make a TC: the round moves
	s = newSceneKeys(t, fuzzValidators, fuzzKey)
	for _, m := range seeds[2][:2] {
		env, _ := rlp.EncodeToBytes(&envelope{Code: m.Code, Data: m.Data})
		_ = s.c.HandleMessage(s.h.addrs[int(m.From)], env)
	}
	for _, m := range seeds[7] {
		env, _ := rlp.EncodeToBytes(&envelope{Code: m.Code, Data: m.Data})
		_ = s.c.HandleMessage(s.h.addrs[int(m.From)], env)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.round() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r := s.round(); r < 4 {
		t.Fatalf("round %d after the timeouts of a TC", r)
	}
}

// The encoding of the messages: a message which decodes is one which encodes back to the bytes it came from.
func FuzzMessageEncoding(f *testing.F) {
	for _, seq := range fuzzSeeds(f) {
		for _, m := range seq {
			f.Add(m.Code, m.Data)
		}
	}
	f.Fuzz(func(t *testing.T, code uint8, data []byte) {
		var v interface{}
		switch code {
		case msgVote:
			v = new(voteMsg)
		case msgTimeout:
			v = new(timeoutMsg)
		case msgGetBlock:
			v = new(common.Hash)
		default:
			return
		}
		if rlp.DecodeBytes(data, v) != nil {
			return
		}
		again, err := rlp.EncodeToBytes(v)
		if err != nil {
			t.Fatalf("a decoded message does not encode: %v", err)
		}
		if string(again) != string(data) {
			t.Fatalf("message %d: %x encodes back to %x", code, data, again)
		}
	})
}
