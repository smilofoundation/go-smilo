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
	"crypto/ecdsa"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// ---------------------------------------------------------------------------------------------------------------------
// The rules of the core one at a time: the core of validator 0 on a network which the test plays.

type sent struct {
	to   common.Address // zero for a broadcast
	code uint8
	raw  []byte
}

type recorder struct {
	*fakeHost
	mu2  sync.Mutex
	sent []sent
	// the relay: the validators which are peers, and what was passed on
	peers map[common.Address]bool
	fwd   []forwarded
}

type forwarded struct {
	code   uint8
	except []common.Address
	raw    []byte
}

func (r *recorder) IsPeer(to common.Address) bool {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	return r.peers[to]
}

func (r *recorder) Forward(payload []byte, except ...common.Address) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.fwd = append(r.fwd, forwarded{env.Code, except, payload})
	r.mu2.Unlock()
	return nil
}

// passedOn is what was passed on, of the code, and forgets it.
func (r *recorder) passedOn(code uint8) []forwarded {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	var out, rest []forwarded
	for _, f := range r.fwd {
		if f.code == code {
			out = append(out, f)
		} else {
			rest = append(rest, f)
		}
	}
	r.fwd = rest
	return out
}

func (r *recorder) Send(to common.Address, payload []byte) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.sent = append(r.sent, sent{to, env.Code, env.Data})
	r.mu2.Unlock()
	return nil
}
func (r *recorder) Broadcast(payload []byte) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.sent = append(r.sent, sent{common.Address{}, env.Code, env.Data})
	r.mu2.Unlock()
	return nil
}
func (r *recorder) take(code uint8) []sent {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	var out, rest []sent
	for _, s := range r.sent {
		if s.code == code {
			out = append(out, s)
		} else {
			rest = append(rest, s)
		}
	}
	r.sent = rest
	return out
}

type scene struct {
	t   *testing.T
	h   *hub
	rec *recorder
	c   *Core
	mc  types.MonadChain
}

func newScene(t *testing.T, n int) *scene {
	h := newNetwork(t, n)
	rec := &recorder{fakeHost: h.hosts[0]}
	c := NewCore(rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, mc: types.MonadChain{Validators: h.addrs, Genesis: h.genesis.Hash()}}
}

func (s *scene) key(i int) *ecdsa.PrivateKey { return s.h.hosts[i].key }

func (s *scene) quorum() []int { return all(s.c.q) }

func (s *scene) genesisQC() *types.MonadQC { return &types.MonadQC{BlockHash: s.h.genesis.Hash()} }

// qc is the certificate of the block in the view, signed by the validators.
func (s *scene) qc(b *types.Block, view uint64, signers ...int) *types.MonadQC {
	qc := &types.MonadQC{View: view, BlockHash: b.Hash()}
	for _, i := range signers {
		sig, err := crypto.Sign(types.MonadVoteHash(view, b.Hash()).Bytes(), s.key(i))
		require.NoError(s.t, err)
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

// block is the block of the leader of the view, on the parent, with the QC of it.
func (s *scene) block(parent *types.Block, view uint64, qc *types.MonadQC) *types.Block {
	leader := int(view % uint64(len(s.h.hosts)))
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: s.h.addrs[leader], MixDigest: types.MonadDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash, Time: parent.Time(),
		Extra: make([]byte, types.BFTExtraVanity)}
	extra := &types.MonadExtra{BlockView: view, QC: qc}
	require.NoError(s.t, types.SetMonadExtra(header, extra))
	hash, err := types.MonadSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), s.key(leader))
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetMonadExtra(header, extra))
	return types.NewBlockWithHeader(header)
}

// proposal is what the leader of the view sends.
func (s *scene) proposal(b *types.Block, view uint64, tc *types.MonadTC, nec *types.MonadNEC) *proposalMsg {
	leader := int(view % uint64(len(s.h.hosts)))
	sig, err := crypto.Sign(types.MonadProposalID(b.Hash(), view).Bytes(), s.key(leader))
	require.NoError(s.t, err)
	return &proposalMsg{View: view, Block: b, Sig: sig, TC: tc, NEC: nec}
}

func (s *scene) tip(p *proposalMsg) *types.MonadTip { return tipOf(p) }

// try gives the core the message and returns what it answers: an error is a message which the peer is dropped for.
func (s *scene) try(from int, code uint8, v interface{}) error {
	data, err := rlp.EncodeToBytes(v)
	require.NoError(s.t, err)
	env, _ := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	return s.c.HandleMessage(s.h.addrs[from], env)
}

// deliver is try for a message which may be refused without a fuss: the test looks at what the core did.
func (s *scene) deliver(from int, code uint8, v interface{}) { _ = s.try(from, code, v) }

func (s *scene) propose(p *proposalMsg) {
	s.deliver(int(p.View%uint64(len(s.h.hosts))), msgProposal, p)
}

func (s *scene) votes() []voteMsg {
	var out []voteMsg
	for _, m := range s.rec.take(msgVote) {
		var v voteMsg
		require.NoError(s.t, rlp.DecodeBytes(m.raw, &v))
		out = append(out, v)
	}
	return out
}

func (s *scene) view() uint64 { return s.c.Snapshot().View }

// timeout is the timeout message of validator i in the view, with the tip (or without) and the certificate of the view before.
func (s *scene) timeout(i int, view uint64, tip *types.MonadTip, qc *types.MonadQC, lastQC *types.MonadQC, lastTC *types.MonadTC) *timeoutMsg {
	m := &timeoutMsg{View: view, LastQC: lastQC, LastTC: lastTC}
	var err error
	if tip != nil {
		m.Tip = tip
		m.TipVote, err = crypto.Sign(types.MonadVoteHash(view, tip.Header.Hash()).Bytes(), s.key(i))
		require.NoError(s.t, err)
		qcView := tipQCView(tip)
		m.Sig, err = crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, view, tip.View, qcView).Bytes(), s.key(i))
	} else {
		m.QC = qc
		m.Sig, err = crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, view, 0, qc.View).Bytes(), s.key(i))
	}
	require.NoError(s.t, err)
	return m
}

// chain builds the blocks of the views 1..n on the genesis, all by the happy path, and gives the proposals and QCs.
type happy struct {
	blocks []*types.Block // blocks[0] is the genesis
	qcs    []*types.MonadQC
	props  []*proposalMsg
}

func (s *scene) happy(n int) *happy {
	hp := &happy{blocks: []*types.Block{s.h.genesis}, qcs: []*types.MonadQC{s.genesisQC()}}
	for v := 1; v <= n; v++ {
		b := s.block(hp.blocks[v-1], uint64(v), hp.qcs[v-1])
		hp.blocks = append(hp.blocks, b)
		hp.props = append(hp.props, s.proposal(b, uint64(v), nil, nil))
		hp.qcs = append(hp.qcs, s.qc(b, uint64(v), s.quorum()...))
	}
	return hp
}

// A block whose body is not the one of its header has the hash of the right one: it is dropped wherever it comes from,
// and does not keep the right one out.
func TestBlockWithAnotherBody(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	bad := b1.WithBody(types.Body{Transactions: []*types.Transaction{types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, big.NewInt(1), nil)}})
	require.Equal(t, b1.Hash(), bad.Hash())
	assert.Error(t, s.try(1, msgProposal, s.proposal(bad, 1, nil, nil)))
	assert.Error(t, s.try(1, msgProposalResponse, bad))
	assert.Error(t, s.try(1, msgBlock, bad))
	assert.Empty(t, s.votes())
	s.propose(s.proposal(b1, 1, nil, nil))
	assert.Len(t, s.votes(), 2, "one vote, to the leader of the view and to the one of the next")
}
