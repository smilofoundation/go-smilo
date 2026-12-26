// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package monadbft

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The rules of the header, one at a time.
func TestHeaderRules(t *testing.T) {
	s := newScene(t, 4)
	b := s.h.hosts[0].b
	chain := stubChain{h: s.rec.fakeHost}
	hp := s.happy(2)
	require.NoError(t, s.rec.StoreBlock(hp.blocks[1]))
	b1, qc1 := hp.blocks[1], hp.qcs[1]
	require.NoError(t, b.verifyHeader(chain, hp.blocks[1].Header(), nil))
	require.NoError(t, b.verifyHeader(chain, hp.blocks[2].Header(), nil))

	reseal := func(h *types.Header, key int, mutate func(*types.MonadExtra)) *types.Header {
		e, err := types.ExtractMonadExtra(h)
		require.NoError(t, err)
		mutate(e)
		e.Seal = nil
		require.NoError(t, types.SetMonadExtra(h, e))
		hash, _ := types.MonadSealHash(h)
		e.Seal, _ = crypto.Sign(hash.Bytes(), s.key(key))
		require.NoError(t, types.SetMonadExtra(h, e))
		return h
	}
	mk := func(view uint64, qc *types.MonadQC, mutate func(*types.Header)) *types.Header {
		h := s.block(b1, view, qc).Header()
		if mutate != nil {
			mutate(h)
			return reseal(h, int(view%4), func(*types.MonadExtra) {})
		}
		return h
	}
	stranger, _ := crypto.GenerateKey()
	cases := map[string]struct {
		h    *types.Header
		want error
	}{
		"nonce":                             {mk(2, qc1, func(h *types.Header) { h.Nonce = types.BlockNonce{1} }), errInvalidNonce},
		"mix digest":                        {mk(2, qc1, func(h *types.Header) { h.MixDigest = types.QBFTDigest }), errInvalidMixDigest},
		"uncles":                            {mk(2, qc1, func(h *types.Header) { h.UncleHash = common.Hash{1} }), errInvalidUncles},
		"difficulty":                        {mk(2, qc1, func(h *types.Header) { h.Difficulty = big.NewInt(2) }), errInvalidDiff},
		"leader":                            {mk(2, qc1, func(h *types.Header) { h.Coinbase = s.h.addrs[3] }), errInvalidLeader},
		"unknown parent":                    {mk(2, qc1, func(h *types.Header) { h.ParentHash = common.Hash{9} }), consensus.ErrUnknownAncestor},
		"view not after the QC":             {s.block(b1, 1, qc1).Header(), errInvalidView},
		"a QC below the view of the parent": {s.block(b1, 3, &types.MonadQC{View: 0, BlockHash: b1.Hash()}).Header(), errInvalidView}, // (the QC is not valid either: the view rule comes first, the pairing of a QC last)
	}
	for name, tc := range cases {
		err := b.verifyHeader(chain, tc.h, nil)
		assert.True(t, errors.Is(err, tc.want), "%s: %v", name, err)
	}
	// the QC of the parent can be of a later view than the view the parent was made in (a proposal again), and a block can be made in
	// any later view
	qc7 := s.qc(b1, 7, s.quorum()...)
	assert.NoError(t, b.verifyHeader(chain, s.block(b1, 9, qc7).Header(), nil), "a QC of a proposal again of the parent")
	// the QC of a block cannot be of a view before the view the block was made in
	b3 := s.block(hp.blocks[2], 5, s.qc(hp.blocks[2], 4, s.quorum()...)) // the parent b2 was made in view 2, its QC is of view 4: fine
	require.NoError(t, s.rec.StoreBlock(hp.blocks[2]))
	require.NoError(t, b.verifyHeader(chain, b3.Header(), nil))
	low := s.block(hp.blocks[2], 5, s.qc(hp.blocks[2], 1, s.quorum()...)) // a QC of view 1 for a block made in view 2
	assert.True(t, errors.Is(b.verifyHeader(chain, low.Header(), nil), errInvalidView), "a QC which is older than its block")
	// the QC: another block, too few signatures, a stranger, a signature twice
	assert.Error(t, b.verifyHeader(chain, s.block(b1, 2, &types.MonadQC{View: 1, BlockHash: common.Hash{1}, Sigs: qc1.Sigs}).Header(), nil))
	assert.Error(t, b.verifyHeader(chain, s.block(b1, 2, &types.MonadQC{View: 1, BlockHash: b1.Hash(), Sigs: qc1.Sigs[:2]}).Header(), nil))
	sig, _ := crypto.Sign(types.MonadVoteHash(1, b1.Hash()).Bytes(), stranger)
	assert.Error(t, b.verifyHeader(chain, s.block(b1, 2, &types.MonadQC{View: 1, BlockHash: b1.Hash(), Sigs: [][]byte{qc1.Sigs[0], qc1.Sigs[1], sig}}).Header(), nil))
	assert.Error(t, b.verifyHeader(chain, s.block(b1, 2, &types.MonadQC{View: 1, BlockHash: b1.Hash(), Sigs: [][]byte{qc1.Sigs[0], qc1.Sigs[0], qc1.Sigs[1]}}).Header(), nil))
	// the first block has the genesis QC, and only that
	assert.Error(t, b.verifyHeader(chain, s.block(s.h.genesis, 1, &types.MonadQC{BlockHash: common.Hash{1}}).Header(), nil))
	// a header changed after it was sealed, and the other form of a seal
	h := s.block(b1, 2, qc1).Header()
	h2 := types.CopyHeader(h)
	h2.GasLimit++
	assert.Error(t, b.verifyHeader(chain, h2, nil))
	flip := types.CopyHeader(h)
	e, _ := types.ExtractMonadExtra(flip)
	n := crypto.S256().Params().N
	sv := new(big.Int).SetBytes(e.Seal[32:64])
	copy(e.Seal[32:64], new(big.Int).Sub(n, sv).FillBytes(make([]byte, 32)))
	e.Seal[64] ^= 1
	require.NoError(t, types.SetMonadExtra(flip, e))
	assert.Error(t, b.verifyHeader(chain, flip, nil), "the other form of the seal is another hash of the same block")
	// the timestamp
	b.period = 5
	assert.True(t, errors.Is(b.verifyHeader(chain, s.block(b1, 2, qc1).Header(), nil), errInvalidTimestamp))
	b.period = 0
	assert.NoError(t, b.verifyHeader(chain, s.h.genesis.Header(), nil))
}

// The proposals which the core refuses (the core alone: the host does not check the header).
func TestProposalChecks(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.votes()
	// from a validator which is not the leader, from a stranger
	data, _ := rlp.EncodeToBytes(hp.props[1])
	env, _ := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data})
	require.NoError(t, s.c.HandleMessage(s.h.addrs[3], env))
	assert.Empty(t, s.votes())
	assert.Error(t, s.c.HandleMessage(common.Address{9}, env))
	// a proposal whose signature is of another validator
	bad := *hp.props[1]
	bad.Sig, _ = crypto.Sign(types.MonadProposalID(bad.Block.Hash(), 2).Bytes(), s.key(3))
	assert.Error(t, s.try(2, msgProposal, &bad), "the proposal is not signed by the leader")
	assert.Empty(t, s.votes())
	// a proposal of a view the validator is not in, far ahead
	far := s.proposal(s.block(hp.blocks[2], 1000, hp.qcs[2]), 1000, nil, nil)
	s.propose(far)
	assert.Empty(t, s.votes())
	// the happy proposal with the TC or the NEC it should not have
	tc := &types.MonadTC{View: 1, HighQC: hp.qcs[1]}
	withTC := s.proposal(hp.blocks[2], 2, tc, nil)
	s.propose(withTC)
	assert.Empty(t, s.votes(), "a TC which is not valid")
	// and the good one is voted for
	s.propose(hp.props[1])
	assert.NotEmpty(t, s.votes())
}

// A proposal again of a block other than the high tip of its TC, or without a TC, is refused; so is a fresh proposal after a failed view
// without the TC or the NEC which allows it.
func TestProposalAgainChecks(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.votes()
	tip1 := s.tip(hp.props[0])
	tc := &types.MonadTC{View: 1, HighTip: tip1}
	for _, i := range []int{1, 2, 3} {
		sig, _ := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 1, 1, 0).Bytes(), s.key(i))
		tc.Entries = append(tc.Entries, types.MonadTimeout{TipView: 1, QCView: 0, Sig: sig})
	}
	require.NoError(t, tc.Verify(s.mc))
	s.deliver(2, msgTC, tc)
	// a proposal again with no TC
	assert.Error(t, s.try(2, msgProposal, s.proposal(hp.blocks[1], 2, nil, nil)))
	assert.Empty(t, s.votes())
	// a fresh block of view 2 on the genesis QC after a failed view, with no TC and no NEC
	fresh := s.block(s.h.genesis, 2, s.genesisQC())
	assert.Error(t, s.try(2, msgProposal, s.proposal(fresh, 2, nil, nil)))
	assert.Empty(t, s.votes(), "a fresh block after a failed view needs a TC with a high QC or an NEC")
	// the proposal again of another block of view 1 (the leader of view 1 equivocated) than the high tip
	otherBlock := s.block(s.h.genesis, 1, s.genesisQC())
	oh := otherBlock.Header()
	oh.GasLimit += 9
	oe, _ := types.ExtractMonadExtra(oh)
	oe.Seal = nil
	require.NoError(t, types.SetMonadExtra(oh, oe))
	ohash, _ := types.MonadSealHash(oh)
	oe.Seal, _ = crypto.Sign(ohash.Bytes(), s.key(1))
	require.NoError(t, types.SetMonadExtra(oh, oe))
	assert.Error(t, s.try(2, msgProposal, s.proposal(types.NewBlockWithHeader(oh), 2, tc, nil)), "not the block of the high tip")
	// the proposal again signed by another validator than the leader of the view
	badSig := s.proposal(hp.blocks[1], 2, tc, nil)
	badSig.Sig, _ = crypto.Sign(types.MonadProposalID(hp.blocks[1].Hash(), 2).Bytes(), s.key(3))
	assert.Error(t, s.try(2, msgProposal, badSig), "a proposal again which the leader of the view did not sign")
	// the proposal again in a view which is not the one after the TC
	assert.Error(t, s.try(3, msgProposal, s.proposal(hp.blocks[1], 3, tc, nil)), "view 3 after the TC of view 1")
	assert.Empty(t, s.votes())
	// the proposal again of the high tip, with its TC: voted for
	s.propose(s.proposal(hp.blocks[1], 2, tc, nil))
	assert.NotEmpty(t, s.votes())
}

// A certificate proves itself however far ahead it is: a validator which was away goes to the view after it.
func TestTimeoutCertificateFromFarAhead(t *testing.T) {
	s := newScene(t, 4)
	view := uint64(maxAhead + 50)
	tc := &types.MonadTC{View: view, HighQC: s.genesisQC()}
	for _, i := range []int{1, 2, 3} {
		sig, err := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, view, 0, 0).Bytes(), s.key(i))
		require.NoError(t, err)
		tc.Entries = append(tc.Entries, types.MonadTimeout{QCView: 0, Sig: sig})
	}
	require.NoError(t, tc.Verify(s.mc))
	s.deliver(2, msgTC, tc)
	assert.Equal(t, view+1, s.view())
}
