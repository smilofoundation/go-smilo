package monadbft

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// FuzzHandleMessage gives a fresh core of validator 0 any bytes as a message of a validator (a peer or a stranger), on a chain with
// signatures and on one with BLS keys: nothing panics, and the view of the core never goes down. The keys are fixed, so that the seeds
// (valid messages of both forms) are signed by the same validators in every run and the fuzzer starts from messages which reach the
// checks of the certificates.
func FuzzHandleMessage(f *testing.F) {
	scenes := map[bool]*scene{}
	for _, bls := range []bool{false, true} {
		bls := bls
		fixedKeys("fuzz-monadbft", func() { scenes[bls] = newSceneOf(f, 4, bls) })
	}
	for _, bls := range []bool{false, true} {
		s := scenes[bls]
		s.c.Stop()
		hp := s.happy(3)
		tip2 := s.tip(hp.props[1])
		tip3 := s.tip(hp.props[2])
		tc := s.tcOf(3, map[int][2]uint64{1: {3, 2}, 2: {3, 2}, 3: {3, 2}})
		tc.HighTip = tip3
		qcTC := s.tcOf(3, map[int][2]uint64{1: {0, 2}, 2: {0, 2}, 3: {0, 2}})
		qcTC.HighQC = hp.qcs[2]
		seeds := [][]byte{
			s.envelope(msgProposal, hp.props[0]),
			s.envelope(msgProposal, hp.props[2]),
			s.envelope(msgProposal, s.proposal(hp.blocks[3], 4, tc, nil)),
			s.envelope(msgProposal, s.proposal(s.block(hp.blocks[2], 4, hp.qcs[2]), 4, tc, s.necOf(4, 2, 1, 2, 3))),
			s.envelope(msgVote, s.voteMsg(1, 3, hp.blocks[3].Hash())),
			s.envelope(msgTimeout, s.timeout(1, 4, tip3, nil, hp.qcs[3], nil)),
			s.envelope(msgTimeout, s.timeout(2, 3, nil, hp.qcs[2], hp.qcs[2], nil)),
			s.envelope(msgTimeout, s.timeout(3, 4, tip2, nil, nil, tc)),
			s.envelope(msgNE, s.neMsg(1, 4, 2)),
			s.envelope(msgQC, hp.qcs[3]),
			s.envelope(msgQC, hp.qcs[1]),
			s.envelope(msgQC, &types.MonadQC{View: 9, BlockHash: hp.blocks[3].Hash()}),
			s.envelope(msgTC, tc),
			s.envelope(msgTC, qcTC),
			s.envelope(msgProposalRequest, tc),
			s.envelope(msgProposalResponse, hp.blocks[3]),
			s.envelope(msgBlock, hp.blocks[2]),
			s.envelope(msgGetBlock, hp.blocks[2].Hash()),
		}
		for _, d := range seeds {
			f.Add(d, uint8(1), bls)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, from uint8, bls bool) {
		s := scenes[bls]
		s.rec.mu.Lock()
		s.rec.state = nil
		s.rec.mu.Unlock()
		cfg := Config{RoundTimeout: time.Hour, Evidence: newStore()}
		if bls {
			cfg.Certs = s.h.certs[0]
		}
		c := NewCore(s.rec, cfg)
		if err := c.Start(s.h.genesis); err != nil {
			t.Fatal(err)
		}
		defer c.Stop()
		sender := common.Address{9, from}
		if from%5 != 4 { // a validator, mostly
			sender = s.h.addrs[int(from%5)%len(s.h.addrs)]
		}
		before := c.Snapshot().View
		_ = c.HandleMessage(sender, data)
		if after := c.Snapshot().View; after < before {
			t.Fatalf("the view went from %d to %d", before, after)
		}
	})
}

// FuzzMonadExtra: bytes which decode as the extra data of a header and are canonical encode to the same bytes, the seal hash is made from
// them, and nothing panics.
func FuzzMonadExtra(f *testing.F) {
	f.Add([]byte{})
	for _, bls := range []bool{false, true} {
		var s *scene
		fixedKeys("fuzz-monadbft", func() { s = newSceneOf(f, 4, bls) })
		s.c.Stop()
		hp := s.happy(2)
		for _, b := range hp.blocks[1:] {
			f.Add(b.Header().Extra)
		}
		// the headers of a chain with votes: a vote, the key and its proof of a validator to add, the checkpoint
		n := newVoteNetOpts(f, true, bls)
		parent, view := n.genesis, uint64(0)
		for i := 0; i < 10; i++ {
			var vote *types.ValidatorVote
			if i < 5 {
				vote = addVote(n.joiner)
			}
			b := n.block(parent, view, view+1, vote, nil)
			if err := n.insert(b); err != nil {
				f.Fatal(err)
			}
			f.Add(b.Header().Extra)
			parent, view = b, view+1
		}
	}
	f.Fuzz(func(t *testing.T, extra []byte) {
		h := &types.Header{Extra: extra}
		e, err := types.CanonicalMonadExtra(h)
		if err != nil {
			return
		}
		// what is canonical encodes to the very bytes it came from: one encoding for one header
		again := &types.Header{Extra: make([]byte, types.BFTExtraVanity)}
		if len(extra) >= types.BFTExtraVanity {
			copy(again.Extra, extra[:types.BFTExtraVanity])
		}
		if err := types.SetMonadExtra(again, e); err != nil {
			t.Fatalf("a canonical extra which does not encode: %v", err)
		}
		if string(again.Extra) != string(extra) {
			t.Fatalf("a canonical extra which is not the encoding of what it says")
		}
		if e.QC == nil {
			return
		}
		if _, err := types.MonadSealHash(h); err != nil {
			t.Fatalf("a canonical extra without a seal hash: %v", err)
		}
	})
}
