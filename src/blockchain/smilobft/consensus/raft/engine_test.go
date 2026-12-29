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

package raft

import (
	"bytes"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"
)

// signed makes the block a member would propose on the parent, signed by the key.
func signed(t *testing.T, b *Backend, parent *types.Block, mutate func(*types.Header)) *types.Block {
	t.Helper()
	header := &types.Header{
		ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), Time: parent.Time() + 1,
		Coinbase: b.address, MixDigest: types.RaftDigest, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
		Extra: make([]byte, types.RaftExtraVanity+types.RaftExtraSeal), GasLimit: parent.GasLimit(),
	}
	if mutate != nil {
		mutate(header)
	}
	hash, err := types.RaftSealHash(header)
	if err != nil {
		return types.NewBlockWithHeader(header) // an extra of the wrong length: nothing to sign
	}
	sig, err := crypto.Sign(hash.Bytes(), b.key)
	require.NoError(t, err)
	copy(header.Extra[types.RaftExtraVanity:], sig)
	return types.NewBlockWithHeader(header)
}

func oneMember(t *testing.T) (*Backend, *fakeChain) {
	h := newCluster(t, 3)
	b := h.members[0].b
	b.period = 1
	return b, h.members[0].chain
}

// Every rule of the header, one at a time: a block which breaks it is refused, and the good one is not.
func TestHeaderRules(t *testing.T) {
	b, c := oneMember(t)
	chain := stubChain{c: c}
	parent := c.head()
	good := signed(t, b, parent, nil)
	require.NoError(t, b.verifyHeader(chain, good.Header(), nil))
	require.NoError(t, b.VerifySeal(chain, good.Header()))

	stranger, err := crypto.GenerateKey()
	require.NoError(t, err)
	other := &Backend{key: stranger, address: crypto.PubkeyToAddress(stranger.PublicKey)}

	cases := map[string]struct {
		block *types.Block
		want  error
	}{
		"extra too short":    {signed(t, b, parent, func(h *types.Header) { h.Extra = h.Extra[:90] }), errInvalidExtra},
		"extra too long":     {signed(t, b, parent, func(h *types.Header) { h.Extra = append(h.Extra, 0) }), errInvalidExtra},
		"nonce":              {signed(t, b, parent, func(h *types.Header) { h.Nonce = types.BlockNonce{1} }), errInvalidNonce},
		"mix digest":         {signed(t, b, parent, func(h *types.Header) { h.MixDigest = types.QBFTDigest }), errInvalidMixDigest},
		"uncle hash":         {signed(t, b, parent, func(h *types.Header) { h.UncleHash = common.Hash{1} }), errInvalidUncles},
		"difficulty":         {signed(t, b, parent, func(h *types.Header) { h.Difficulty = big.NewInt(2) }), errInvalidDiff},
		"no difficulty":      {signed(t, b, parent, func(h *types.Header) { h.Difficulty = nil }), errInvalidDiff},
		"time within period": {signed(t, b, parent, func(h *types.Header) { h.Time = parent.Time() }), errInvalidTimestamp},
		"unknown parent":     {signed(t, b, parent, func(h *types.Header) { h.ParentHash = common.Hash{9} }), consensus.ErrUnknownAncestor},
		"a stranger signs":   {signed(t, other, parent, func(h *types.Header) { h.Coinbase = other.address }), errUnauthorized},
		"coinbase is not the signer": {signed(t, b, parent, func(h *types.Header) {
			h.Coinbase = common.Address(b.config.Members[1])
		}), errInvalidCoinbase},
	}
	for name, tc := range cases {
		err := b.verifyHeader(chain, tc.block.Header(), nil)
		assert.True(t, errors.Is(err, tc.want), "%s: %v", name, err)
	}

	// a header changed after it was signed: the signature is a stranger's now
	tampered := good.Header()
	tampered.GasLimit++
	assert.Error(t, b.verifyHeader(chain, tampered, nil))
	assert.Error(t, b.VerifySeal(chain, tampered))
	// the same block is not refused for being old or from the future: there is no clock in the rules
	far := signed(t, b, parent, func(h *types.Header) { h.Time = uint64(time.Now().Unix()) + 1<<20 })
	assert.NoError(t, b.verifyHeader(chain, far.Header(), nil))
	// uncles
	assert.Error(t, b.VerifyUncles(nil, good.WithBody(types.Body{Uncles: []*types.Header{{}}})))
}

// The rules of the apply loop, which every node follows to the same result.
func applyTo(t *testing.T, b *Backend, blk *types.Block, stop <-chan struct{}) error {
	data, err := rlp.EncodeToBytes(blk)
	require.NoError(t, err)
	return b.apply(1, data, stop)
}

func TestApplyRules(t *testing.T) {
	old1, old2 := pendingWait, retryWait
	pendingWait, retryWait = 5*time.Millisecond, 5*time.Millisecond
	defer func() { pendingWait, retryWait = old1, old2 }()

	b, c := oneMember(t)
	m := &tmember{b: b, chain: c}
	b.head, b.insert = c.head, m.insert
	// m.insert checks the rules of the header with the engine

	g := c.head()
	b1 := signed(t, b, g, nil)
	// at the head: inserted
	require.NoError(t, applyTo(t, b, b1, nil))
	assert.Equal(t, b1.Hash(), c.head().Hash())
	// the same block again, and another block at its height: skipped, the head does not move
	require.NoError(t, applyTo(t, b, b1, nil))
	rival := signed(t, b, g, func(h *types.Header) { h.GasLimit += 7 })
	require.NoError(t, applyTo(t, b, rival, nil))
	assert.Equal(t, b1.Hash(), c.head().Hash())
	// above the head by one, on another parent: dropped
	stale := signed(t, b, rival, nil)
	require.NoError(t, applyTo(t, b, stale, nil))
	assert.Equal(t, b1.Hash(), c.head().Hash())
	// above the head by two: it waits, and goes in when the chain is level (the sync of the node brings the block between)
	b2 := signed(t, b, b1, nil)
	b3 := signed(t, b, b2, nil)
	done := make(chan error, 1)
	go func() { done <- applyTo(t, b, b3, nil) }()
	select {
	case <-done:
		t.Fatal("a block above the head was applied")
	case <-time.After(60 * time.Millisecond):
	}
	require.NoError(t, m.insert(b2)) // the sync
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the block did not go in when the chain was level")
	}
	assert.Equal(t, b3.Hash(), c.head().Hash())
	// waiting ends with the node
	stop := make(chan struct{})
	b5 := signed(t, b, signed(t, b, b3, nil), nil)
	go func() { done <- applyTo(t, b, b5, stop) }()
	time.Sleep(30 * time.Millisecond)
	close(stop)
	assert.True(t, errors.Is(<-done, errNodeStopped))

	// a block which does not pass the rules is dropped after three tries, and the log goes on
	bad := signed(t, b, b3, func(h *types.Header) { h.Difficulty = big.NewInt(5) })
	tries := 0
	b.insert = func(blk *types.Block) error { tries++; return m.insert(blk) }
	require.NoError(t, applyTo(t, b, bad, nil))
	assert.Equal(t, 3, tries)
	assert.Equal(t, b3.Hash(), c.head().Hash())

	// an error which is not about the block is tried again, as long as it lasts
	b4 := signed(t, b, b3, nil)
	tries = 0
	b.insert = func(blk *types.Block) error {
		tries++
		if tries < 6 {
			return consensus.ErrFutureBlock
		}
		return m.insert(blk)
	}
	require.NoError(t, applyTo(t, b, b4, nil))
	assert.Equal(t, 6, tries)
	assert.Equal(t, b4.Hash(), c.head().Hash())

	// a known block is not an error
	b.insert = func(*types.Block) error { return core.ErrKnownBlock }
	b5ok := signed(t, b, b4, nil)
	require.NoError(t, applyTo(t, b, b5ok, nil))

	// an entry which is not a block is dropped
	require.NoError(t, b.apply(9, []byte{0xc1, 0x01}, nil))
	// no chain: an error, not a panic
	b.head = nil
	assert.True(t, errors.Is(applyTo(t, b, b5ok, nil), errNotStarted))
}

// raftMessage is a message of the wire from the member with the id, to the one with another.
func raftMessage(t *testing.T, m raftpb.Message) p2p.Msg {
	data, err := m.Marshal()
	require.NoError(t, err)
	enc, err := rlp.EncodeToBytes(data)
	require.NoError(t, err)
	return p2p.Msg{Code: raftMsg, Size: uint32(len(enc)), Payload: bytes.NewReader(enc)}
}

func TestHandleMsgChecksTheSender(t *testing.T) {
	h := newCluster(t, 3)
	m := h.members[0]
	addr2, addr3 := h.members[1].b.address, h.members[2].b.address
	// the engine is stopped: a message is taken and ignored, without an error (an error would drop the peer)
	handled, err := m.b.HandleMsg(addr2, raftMessage(t, raftpb.Message{Type: raftpb.MsgHeartbeat, From: 2, To: 1, Term: 5}), nil)
	assert.True(t, handled)
	assert.NoError(t, err)

	m.start(t)
	lead := func() uint64 { return m.b.nd.leader() }
	hb := func(from uint64, to uint64, typ raftpb.MessageType, term uint64) raftpb.Message {
		return raftpb.Message{Type: typ, From: from, To: to, Term: term}
	}
	send := func(who common.Address, msg raftpb.Message) {
		handled, err := m.b.HandleMsg(who, raftMessage(t, msg), nil)
		assert.True(t, handled)
		assert.NoError(t, err)
		time.Sleep(60 * time.Millisecond)
	}
	// another peer says it is member 2, a message for another member, a message type which the wire does not carry
	send(addr3, hb(2, 1, raftpb.MsgHeartbeat, 7))
	send(addr2, hb(2, 3, raftpb.MsgHeartbeat, 7))
	send(addr2, hb(2, 1, raftpb.MsgProp, 7))
	send(addr2, hb(2, 1, raftpb.MsgHup, 7))
	send(addr2, hb(0, 1, raftpb.MsgHeartbeat, 7))
	send(addr2, hb(9, 1, raftpb.MsgHeartbeat, 7))
	// a snapshot of another cluster
	send(addr2, raftpb.Message{Type: raftpb.MsgSnap, From: 2, To: 1, Term: 7,
		Snapshot: &raftpb.Snapshot{Metadata: raftpb.SnapshotMetadata{Index: 5, Term: 7, ConfState: raftpb.ConfState{Voters: []uint64{1, 2}}}}})
	assert.Equal(t, uint64(0), lead())
	// the real one
	send(addr2, hb(2, 1, raftpb.MsgHeartbeat, 7))
	waitFor(t, "member 2 is the leader", 5*time.Second, func() bool { return lead() == 2 })
	// the term is stored after the write of the log (the leader is stored before it): wait for it, or the check below reads the old one
	waitFor(t, "the term 7 is stored", 10*time.Second, func() bool { return m.b.nd.term.Load() == 7 })
	// an order to campaign at once (a transfer of the leadership) would make this follower stand for election: it is not a message of the wire
	send(addr2, hb(2, 1, raftpb.MsgTimeoutNow, 0))
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, uint64(7), m.b.nd.term.Load(), "a member made this one campaign")
	// not a message, not a raft message
	handled, err = m.b.HandleMsg(addr2, p2p.Msg{Code: 0x07, Payload: bytes.NewReader(nil)}, nil)
	assert.False(t, handled)
	assert.NoError(t, err)
	bad := p2p.Msg{Code: raftMsg, Size: 1, Payload: bytes.NewReader([]byte{0x00})}
	handled, err = m.b.HandleMsg(addr2, bad, nil)
	assert.True(t, handled)
	assert.True(t, errors.Is(err, errDecode))
	junk, _ := rlp.EncodeToBytes([]byte{0xff, 0xff, 0xff})
	handled, err = m.b.HandleMsg(addr2, p2p.Msg{Code: raftMsg, Size: uint32(len(junk)), Payload: bytes.NewReader(junk)}, nil)
	assert.True(t, handled)
	assert.True(t, errors.Is(err, errDecode))
}

// A node which has blocks and lost its log does not start, unless the operator says so.
func TestLostLogIsRefused(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	key, _ := crypto.GenerateKey()
	other, _ := crypto.GenerateKey()
	third, _ := crypto.GenerateKey()
	cfg := &params.RaftConfig{Members: []common.Address{crypto.PubkeyToAddress(key.PublicKey), crypto.PubkeyToAddress(other.PublicKey), crypto.PubkeyToAddress(third.PublicKey)}}
	dir := t.TempDir()

	// no blocks: fine
	_, err := New(cfg, key, db, dir)
	assert.NoError(t, err)
	head := &types.Header{Number: big.NewInt(7), Difficulty: big.NewInt(1)}
	rawdb.WriteHeader(db, head)
	rawdb.WriteHeadBlockHash(db, head.Hash())
	_, err = New(cfg, key, db, dir)
	assert.True(t, errors.Is(err, ErrLostLog), "%v", err)
	// a log with content
	require.NoError(t, os.WriteFile(filepath.Join(dir, walFileName), []byte{1}, 0o600))
	_, err = New(cfg, key, db, dir)
	assert.NoError(t, err)
	// the operator's consent
	dir2 := t.TempDir()
	_, err = New(cfg, key, db, dir2)
	assert.True(t, errors.Is(err, ErrLostLog))
	require.NoError(t, os.WriteFile(filepath.Join(dir2, rejoinFile), nil, 0o600))
	_, err = New(cfg, key, db, dir2)
	assert.NoError(t, err)
	// a node which is not a member has no log to lose, and one with the log in memory has none either
	stranger, _ := crypto.GenerateKey()
	_, err = New(cfg, stranger, db, t.TempDir())
	assert.NoError(t, err)
	_, err = New(cfg, key, db, "")
	assert.NoError(t, err)
}

func TestConfigCheck(t *testing.T) {
	a, b, c := common.Address{1}, common.Address{2}, common.Address{3}
	for name, tc := range map[string]struct {
		members []common.Address
		ok      bool
	}{
		"none": {nil, false}, "one": {[]common.Address{a}, true}, "two": {[]common.Address{a, b}, false},
		"three": {[]common.Address{a, b, c}, true}, "twice": {[]common.Address{a, b, a}, false},
		"zero address": {[]common.Address{a, b, {}}, false},
	} {
		err := (&params.RaftConfig{Members: tc.members}).Check()
		assert.Equal(t, tc.ok, err == nil, "%s: %v", name, err)
		_, nerr := New(&params.RaftConfig{Members: tc.members}, mustKey(t), nil, "")
		assert.Equal(t, tc.ok, nerr == nil, "%s: %v", name, nerr)
	}
}

func mustKey(t *testing.T) *ecdsa.PrivateKey {
	k, err := crypto.GenerateKey()
	require.NoError(t, err)
	return k
}

// The block of the leader is bounded by what one message of the network carries.
func TestSignedBlockIsBounded(t *testing.T) {
	b, c := oneMember(t)
	parent := c.head()
	blk := signed(t, b, parent, nil)
	data, err := b.signedBlock(blk)
	require.NoError(t, err)
	var back types.Block
	require.NoError(t, rlp.DecodeBytes(data, &back))
	assert.NoError(t, b.verifySigner(back.Header()), "the block decoded from the log is the one which was signed")

	big := types.NewTransaction(0, common.Address{1}, big.NewInt(0), 1, big.NewInt(0), make([]byte, maxBlockSize))
	huge := types.NewBlockWithHeader(blk.Header()).WithBody(types.Body{Transactions: []*types.Transaction{big}})
	_, err = b.signedBlock(huge)
	assert.True(t, errors.Is(err, errBlockTooBig))
}

// Seal needs a running engine, and a node which is not a member does not seal.
func TestSealRefusals(t *testing.T) {
	h := newCluster(t, 3)
	b, c := h.members[0].b, h.members[0].chain
	_, err := b.Seal(stubChain{c: c}, signed(t, b, c.head(), nil), nil)
	assert.True(t, errors.Is(err, errNotStarted))

	stranger, _ := crypto.GenerateKey()
	s, err := New(b.config, stranger, nil, "")
	require.NoError(t, err)
	s.mu.Lock()
	require.NoError(t, s.startWith(c.head, (&tmember{b: s, chain: c}).insert, nil))
	s.mu.Unlock()
	assert.Equal(t, "observer", s.role())
	_, err = s.Seal(stubChain{c: c}, signed(t, b, c.head(), nil), nil)
	assert.True(t, errors.Is(err, errNotStarted), "an observer has no node: %v", err)
	assert.NoError(t, s.Stop())
	assert.NoError(t, s.Stop(), "Stop twice is not an error")
}

// A member which has a block at the height already does not wait: Seal is over.
func TestSealReturnsWhenTheHeadIsPast(t *testing.T) {
	h := newCluster(t, 3)
	m := h.members[1] // not the leader of an unstarted cluster: no one leads
	m.b.mu.Lock()
	require.NoError(t, m.b.startWith(m.chain.head, m.insert, nil))
	m.b.mu.Unlock()
	parent := m.chain.head()
	blk := signed(t, m.b, parent, nil)
	require.NoError(t, m.insert(blk))
	got, err := m.b.Seal(stubChain{c: m.chain}, signed(t, m.b, parent, func(h *types.Header) { h.GasLimit += 3 }), nil)
	assert.NoError(t, err)
	assert.Nil(t, got, "Seal never gives a block to the miner: the log decides")
	// it ends with the stop channel too
	stop := make(chan struct{})
	res := make(chan error, 1)
	go func() {
		_, err := m.b.Seal(stubChain{c: m.chain}, signed(t, m.b, m.chain.head(), nil), stop)
		res <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(stop)
	assert.NoError(t, <-res)
}

// A MsgSnap without a snapshot is taken and ignored: it must not take the node down.
func TestSnapshotMessageWithoutSnapshot(t *testing.T) {
	h := newCluster(t, 3)
	m := h.members[0]
	m.start(t)
	handled, err := m.b.HandleMsg(h.members[1].b.address, raftMessage(t, raftpb.Message{Type: raftpb.MsgSnap, From: 2, To: 1, Term: 3}), nil)
	assert.True(t, handled)
	assert.NoError(t, err)
}

// A log which cannot be read does not panic the miner: Start returns, the member says it failed, and does not take part.
func TestStartWithACorruptLog(t *testing.T) {
	h := newCluster(t, 3)
	m := h.members[0]
	require.NoError(t, os.WriteFile(filepath.Join(m.dir, walFileName), bytes.Repeat([]byte{0xAB}, 64), 0o600))
	m.b.mu.Lock()
	err := m.b.startWith(m.chain.head, m.insert, nil)
	m.b.mu.Unlock()
	require.NoError(t, err)
	assert.Equal(t, "failed", m.b.role())
	c := (&API{b: m.b}).Cluster()
	assert.False(t, c.Running)
	assert.Contains(t, c.Error, "corrupt")
	_, err = m.b.Seal(stubChain{c: m.chain}, signed(t, m.b, m.chain.head(), nil), nil)
	assert.Error(t, err)
	assert.NoError(t, m.b.Stop())
}

// A shutdown in the middle of an insert is not a block which breaks the rules.
func TestInterruptedInsertIsTriedAgain(t *testing.T) {
	old1, old2 := pendingWait, retryWait
	pendingWait, retryWait = 5*time.Millisecond, 5*time.Millisecond
	defer func() { pendingWait, retryWait = old1, old2 }()
	b, c := oneMember(t)
	m := &tmember{b: b, chain: c}
	b.head = c.head
	tries := 0
	b.insert = func(blk *types.Block) error {
		tries++
		if tries < 6 {
			return errors.New("insertion is interrupted")
		}
		return m.insert(blk)
	}
	blk := signed(t, b, c.head(), nil)
	require.NoError(t, applyTo(t, b, blk, nil))
	assert.Equal(t, 6, tries)
	assert.Equal(t, blk.Hash(), c.head().Hash())
}
