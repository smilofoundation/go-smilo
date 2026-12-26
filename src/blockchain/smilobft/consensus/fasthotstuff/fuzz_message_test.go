package fasthotstuff

import (
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// FuzzHandleMessage: whatever a peer sends, the core never panics and its round never goes down. The seeds are real messages with
// nested certificates (#212: "fuzz decoders, AggQC has nested aggregates"): a proposal which carries an AggQC with a list of timeouts
// and one with groups of an aggregate (the BLS form), a timeout with an AggQC and a highest QC, a vote, a request for a block, each
// in the form with signatures and the form with aggregates.
func FuzzHandleMessage(f *testing.F) {
	for _, bls := range []bool{false, true} {
		bls := bls
		var s *scene
		var qc func(b *types.Block, round uint64, signers ...int) *types.FastHotStuffQC
		var tc func(round uint64, high *types.FastHotStuffQC, entries map[int]uint64) *types.FastHotStuffTC
		if bls {
			s = newSceneBLS(&testing.T{}, 4, false)
			qc, tc = s.qcBLS, s.tcBLS
		} else {
			s = newScene(&testing.T{}, 4)
			qc, tc = s.qc, s.tc
		}
		g := s.h.genesis
		q1 := qc(g, 0)
		b1 := s.block(g, 1, q1, nil)
		q2 := qc(b1, 1, s.quorum()...)
		agg := tc(2, q2, map[int]uint64{0: 1, 1: 1, 2: 0})
		b3 := s.block(b1, 3, q2, agg)
		seeds := []struct {
			code uint8
			v    interface{}
		}{
			{msgProposal, b1}, {msgProposal, b3},
			{msgTimeout, &timeoutMsg{Round: 2, HighQC: q2, TC: agg, Sig: []byte{1, 2, 3}}},
			{msgTimeout, s.timeoutOf(1, 2, q2)},
			{msgVote, &voteMsg{Round: 1, Hash: b1.Hash(), Sig: []byte{1, 2, 3}}},
			{msgGetBlock, b1.Hash()},
			{msgBlock, b1},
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
	// the cores are made once for each form and fed one message at a time, from a peer which is a validator and from one which is not
	cores := map[bool]*scene{false: newScene(&testing.T{}, 4), true: newSceneBLS(&testing.T{}, 4, false)}
	f.Fuzz(func(t *testing.T, data []byte, bls bool) {
		s := cores[bls]
		before := s.c.Snapshot().Round
		_ = s.c.HandleMessage(s.h.addrs[1], data)
		_ = s.c.HandleMessage(crypto.PubkeyToAddress(s.h.hosts[0].key.PublicKey), data)
		if after := s.c.Snapshot().Round; after < before {
			t.Fatalf("the round went down: %d to %d", before, after)
		}
	})
}
