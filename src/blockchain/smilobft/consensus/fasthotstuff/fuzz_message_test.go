package fasthotstuff

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

const fuzzKeys = "fasthotstuff-fuzz-handle-message"

// fuzzScene is a core of four validators, in the form with signatures or with aggregates, whose keys are the same on every call: the messages
// of the seeds are signed by the validators of the core which reads them, and so they pass its checks of the certificates.
func fuzzScene(t testing.TB, bls bool) (s *scene) {
	fixedKeys(fuzzKeys, func() {
		if bls {
			s = newSceneBLS(t, 4, false)
		} else {
			s = newScene(t, 4)
		}
	})
	return s
}

// FuzzHandleMessage: whatever a peer sends, the core does not panic and its round never goes down. Every input goes to a core of its own
// (the same keys and genesis as the one which signed the seeds), from a validator and from a stranger. The seeds are real messages with nested
// certificates (#212: "fuzz decoders, AggQC has nested aggregates"): a proposal which carries an AggQC with its timeouts, one with groups
// of an aggregate (the form with BLS keys), a timeout with an AggQC and a highest QC, a vote, a request for a block, each in both forms.
// The proposal of round 3 has a parent the core has not seen: it is parked and the block is asked for; the proposal of round 1 is
// verified and voted for.
func FuzzHandleMessage(f *testing.F) {
	for _, bls := range []bool{false, true} {
		s := fuzzScene(f, bls)
		g := s.h.genesis
		var q1, q2 *types.FastHotStuffQC
		var agg *types.FastHotStuffTC
		var b1, b3 *types.Block
		var timeout *timeoutMsg
		if bls {
			q1 = s.qcBLS(g, 0)
			b1 = s.block(g, 1, q1, nil)
			q2 = s.qcBLS(b1, 1, s.quorum()...)
			agg = s.tcBLS(2, q2, map[int]uint64{0: 1, 1: 1, 2: 0})
			timeout = s.timeoutBLS(1, 2, q2)
		} else {
			q1 = s.qc(g, 0)
			b1 = s.block(g, 1, q1, nil)
			q2 = s.qc(b1, 1, s.quorum()...)
			agg = s.tc(2, q2, map[int]uint64{0: 1, 1: 1, 2: 0})
			timeout = s.timeoutOf(1, 2, q2)
		}
		b3 = s.block(b1, 3, q2, agg)
		withTC := &timeoutMsg{Round: timeout.Round, HighQC: q2, TC: agg, Sig: timeout.Sig}
		seeds := []struct {
			code uint8
			v    interface{}
		}{
			{msgProposal, b1}, {msgProposal, b3}, {msgTimeout, timeout}, {msgTimeout, withTC},
			{msgVote, s.voteOf(1, 1, b1)}, {msgGetBlock, b1.Hash()}, {msgBlock, b1},
		}
		if bls {
			seeds[4].v = s.voteBLS(1, 1, b1.Hash())
		}
		for _, seed := range seeds {
			data, err := rlp.EncodeToBytes(seed.v)
			if err != nil {
				f.Fatal(err)
			}
			env, err := rlp.EncodeToBytes(&envelope{Code: seed.code, Data: data})
			if err != nil {
				f.Fatal(err)
			}
			f.Add(env, bls)
		}
	}
	stranger := common.HexToAddress("0x00000000000000000000000000000000000f0221")
	f.Fuzz(func(t *testing.T, data []byte, bls bool) {
		s := fuzzScene(t, bls)
		before := s.round()
		_ = s.c.HandleMessage(s.h.addrs[1], data)
		_ = s.c.HandleMessage(stranger, data)
		if after := s.round(); after < before {
			t.Fatalf("the round went down: %d to %d", before, after)
		}
	})
}
