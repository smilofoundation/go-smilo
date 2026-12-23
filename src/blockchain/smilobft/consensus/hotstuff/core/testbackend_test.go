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

package core

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	elog "github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul/validator"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// makeBlock is a block of the given height. The salt tells blocks of the same height apart.
func makeBlock(number int64) *types.Block { return makeSaltedBlock(number, 0) }

func makeSaltedBlock(number int64, salt uint64) *types.Block {
	return makeBlockBy(number, salt, common.Address{})
}

// makeBlockBy is a block of the height made by the validator with the address: its coinbase.
func makeBlockBy(number int64, salt uint64, coinbase common.Address) *types.Block {
	h := &types.Header{TxHash: types.EmptyTxsHash, Number: big.NewInt(number), Difficulty: big.NewInt(1), MixDigest: types.HotStuffDigest, Time: uint64(number), GasLimit: salt, Coinbase: coinbase}
	if err := types.SetQBFTExtra(h, &types.QBFTExtra{Validators: []common.Address{}}); err != nil {
		panic(err)
	}
	return types.NewBlockWithHeader(h)
}

// A testBackend is one validator of the test network: it signs with a real key, sends to the others through the
// network of the test, and keeps the chain of the blocks it committed.
type testBackend struct {
	evidence []*Evidence
	joining  map[common.Address]bool // who has an open vote to be added
	id       int
	sys      *testSystem
	key      *ecdsa.PrivateKey
	address  common.Address
	vset     istanbul.ValidatorSet
	events   *cmn.TypeMux
	engine   *core

	mu        sync.Mutex
	committed []committedBlock
	// a block which Verify refuses
	badHash common.Hash

	// the safety data the core saves, and a failure of the disk
	state    []byte
	saves    int
	failSave bool
	loadFrom []byte // what a restarted validator finds on disk

	seen map[common.Hash]bool // in a partial mesh: what this validator has sent or been given

	// byzantine: the block which this validator commits is not given to the others (a node which is not honest does not
	// speak for the network)
	byzantine bool
}

type committedBlock struct {
	proposal istanbul.Proposal
	seals    [][]byte
	round    uint64
}

func (b *testBackend) Address() common.Address { return b.address }
func (b *testBackend) Validators(number uint64) istanbul.ValidatorSet {
	if b.sys.setOf != nil {
		return b.sys.setOf(number)
	}
	return b.vset
}
func (b *testBackend) EventMux() *cmn.TypeMux { return b.events }
func (b *testBackend) Gossip(_ istanbul.ValidatorSet, p []byte) error {
	// in a full mesh every message reaches everybody at once: the gossip is left out
	if b.sys.links != nil {
		b.see(p)
		b.sys.deliver(b.id, p)
	}
	return nil
}

// see notes a payload, and tells whether it was noted before: the cache of the known messages of the backend.
func (b *testBackend) see(p []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen == nil {
		b.seen = make(map[common.Hash]bool)
	}
	h := crypto.Keccak256Hash(p)
	old := b.seen[h]
	b.seen[h] = true
	return old
}
func (b *testBackend) HasBadProposal(common.Hash) bool { return false }
func (b *testBackend) Close() error                    { return nil }

// Certificates gives the BLS keys of the height in a system which has them (certificate_test.go).
func (b *testBackend) Certificates(number uint64) (*blscert.Committee, error) {
	if b.sys.certOf == nil {
		return nil, nil
	}
	return b.sys.certOf(b.id, number)
}

func (b *testBackend) Sign(data []byte) ([]byte, error) {
	return crypto.Sign(crypto.Keccak256(data), b.key)
}
func (b *testBackend) Send(to common.Address, p []byte) error {
	if links := b.sys.links; links != nil {
		for id, other := range b.sys.backends {
			if other.address == to && id != b.id && !links(b.id, id) {
				return errors.New("not a peer")
			}
		}
	}
	b.sys.deliverTo(b.id, to, p)
	return nil
}

func (b *testBackend) SaveState(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failSave {
		return errors.New("disk full")
	}
	b.state = append([]byte(nil), data...)
	b.saves++
	return nil
}

func (b *testBackend) LoadState() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loadFrom, nil
}

func (b *testBackend) Broadcast(_ istanbul.ValidatorSet, p []byte) error {
	b.sys.deliver(b.id, p)
	return nil
}

func (b *testBackend) CheckSignature(data []byte, addr common.Address, sig []byte) error {
	signer, err := types.GetSignatureAddress(data, sig)
	if err != nil {
		return err
	}
	if signer != addr {
		return errors.New("wrong signer")
	}
	return nil
}

func (b *testBackend) Verify(p istanbul.Proposal) (time.Duration, error) {
	if b.badHash != (common.Hash{}) && p.Hash() == b.badHash {
		return 0, errors.New("bad block")
	}
	// the blocks of the tests have no state: a state root is a block which does not execute to its root
	if blk, ok := p.(*types.Block); ok && blk.Root() != (common.Hash{}) {
		return 0, errors.New("state root mismatch")
	}
	return 0, nil
}

func (b *testBackend) Commit(p istanbul.Proposal, seals [][]byte, round *big.Int) error {
	b.sys.noteCommit(b.id, p.Number().Uint64(), p.Hash())
	if !b.adopt(committedBlock{p, seals, round.Uint64()}) {
		return nil
	}
	// A validator which was not in the round of the quorum learns the block as a node does: from the block which is
	// propagated (the fetcher and the sync of the eth protocol), not from the consensus messages.
	for _, other := range b.sys.backends {
		if other != b && !b.byzantine {
			other := other
			time.AfterFunc(100*time.Millisecond, func() { other.adopt(committedBlock{p, seals, round.Uint64()}) })
		}
	}
	return nil
}

// adopt puts the block on the chain of the validator, when it is the next one, and starts the next height.
func (b *testBackend) adopt(c committedBlock) bool {
	b.mu.Lock()
	if uint64(len(b.committed))+1 != c.proposal.Number().Uint64() {
		b.mu.Unlock()
		return false
	}
	b.committed = append(b.committed, c)
	b.mu.Unlock()
	go func() { _ = b.events.Post(istanbul.FinalCommittedEvent{}) }()
	return true
}

func (b *testBackend) LastProposal() (istanbul.Proposal, common.Address) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(b.committed); n > 0 {
		return b.committed[n-1].proposal, common.Address{}
	}
	return makeBlock(0), common.Address{}
}

func (b *testBackend) commits() []committedBlock {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]committedBlock(nil), b.committed...)
}

// testSystem is n validators and the network between them.
type testSystem struct {
	backends []*testBackend

	mu sync.Mutex
	// drop decides which messages the network loses: from is the sender, to the receiver.
	drop func(from, to int, msg *message) bool
	// delay is nil or how long a message takes from one validator to another
	delay func(from, to int) time.Duration
	// links is nil in a full mesh; else the pairs of validators which are peers of each other
	links func(a, b int) bool
	// setOf is nil when the validators never change; else the set of each height
	setOf func(number uint64) istanbul.ValidatorSet
	// certOf is nil when the certificates are lists of signatures; else the BLS keys for node id at the height
	certOf func(id int, number uint64) (*blscert.Committee, error)
	quit   chan struct{}

	// every call of Commit: what each validator decided, also when it had decided the height before
	commitMu  sync.Mutex
	commitLog []commitRecord
	addrs     []common.Address
}

type commitRecord struct {
	from   int
	number uint64
	hash   common.Hash
}

func (s *testSystem) noteCommit(from int, number uint64, hash common.Hash) {
	s.commitMu.Lock()
	s.commitLog = append(s.commitLog, commitRecord{from, number, hash})
	s.commitMu.Unlock()
}

// addTwin adds a validator with the key, and so the address, of validator of (a Twins scenario): the messages for the address
// go to both, and the set of validators has the address once.
func (s *testSystem) addTwin(of int, requestTimeout uint64) int {
	src := s.backends[of]
	b := &testBackend{id: len(s.backends), sys: s, key: src.key, address: src.address, events: new(cmn.TypeMux),
		vset: validator.NewSet(s.addrs, istanbul.RoundRobin), byzantine: true}
	cfg := &istanbul.Config{RequestTimeout: requestTimeout, MaxTimeout: 5, BlockPeriod: 1}
	b.engine = New(b, cfg).(*core)
	s.backends = append(s.backends, b)
	return b.id
}

// newTestSystem makes n validators with the given timeout of a round.
func newTestSystem(n int, requestTimeout uint64) *testSystem {
	return newTestSystemKeys(n, requestTimeout, nil)
}

// newTestSystemKeys is a system whose validator i has the key keyOf(i), a random one when keyOf is nil: a fuzz test needs the
// same keys in every process, or the signatures of its seeds mean nothing to the next.
func newTestSystemKeys(n int, requestTimeout uint64, keyOf func(i int) *ecdsa.PrivateKey) *testSystem {
	if v := os.Getenv("HOTSTUFF_TEST_LOG"); v != "" { // the log of the core, for a run which fails ("trace": all of it)
		level := elog.LevelDebug
		if v == "trace" {
			level = elog.LevelTrace
		}
		elog.SetDefault(elog.NewLogger(elog.NewTerminalHandlerWithLevel(os.Stderr, level, false)))
	} else {
		elog.SetDefault(elog.NewLogger(elog.DiscardHandler()))
	}
	sys := &testSystem{quit: make(chan struct{})}
	keys := make([]*ecdsa.PrivateKey, n)
	addrs := make([]common.Address, n)
	for i := range keys {
		if keyOf != nil {
			keys[i] = keyOf(i)
		} else {
			keys[i], _ = crypto.GenerateKey()
		}
		addrs[i] = crypto.PubkeyToAddress(keys[i].PublicKey)
	}
	sys.addrs = addrs
	for i := 0; i < n; i++ {
		b := &testBackend{id: i, sys: sys, key: keys[i], address: addrs[i], events: new(cmn.TypeMux),
			vset: validator.NewSet(addrs, istanbul.RoundRobin)}
		cfg := &istanbul.Config{RequestTimeout: requestTimeout, MaxTimeout: 5, BlockPeriod: 1}
		b.engine = New(b, cfg).(*core)
		sys.backends = append(sys.backends, b)
	}
	return sys
}

func (s *testSystem) deliver(from int, payload []byte) {
	msg := new(message)
	_ = rlpDecode(payload, msg)
	s.mu.Lock()
	drop := s.drop
	s.mu.Unlock()
	for to, b := range s.backends {
		if s.links != nil && to != from && !s.links(from, to) {
			continue
		}
		if drop != nil && drop(from, to, msg) {
			continue
		}
		s.hand(from, to, b, payload)
	}
}

// deliverTo sends the message to one validator (the votes go to the leader only).
func (s *testSystem) deliverTo(from int, to common.Address, payload []byte) {
	msg := new(message)
	_ = rlpDecode(payload, msg)
	s.mu.Lock()
	drop := s.drop
	s.mu.Unlock()
	for id, b := range s.backends {
		if b.address != to {
			continue
		}
		if drop != nil && drop(from, id, msg) {
			return
		}
		s.hand(from, id, b, payload)
	}
}

func (s *testSystem) setDrop(f func(from, to int, msg *message) bool) {
	s.mu.Lock()
	s.drop = f
	s.mu.Unlock()
}

func (s *testSystem) start(t *testing.T) {
	for _, b := range s.backends {
		if err := b.engine.Start(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, b := range s.backends {
			_ = b.engine.Stop()
		}
	})
}

// blockOf is the block of the height which validator i builds: the same for every validator but for the coinbase.
func (s *testSystem) blockOf(i int, number int64) *types.Block {
	return makeBlockBy(number, 0, s.backends[i].address)
}

// request gives every validator the block of its own to propose for the height.
func (s *testSystem) request(number int64) {
	for i, b := range s.backends {
		b, blk := b, s.blockOf(i, number)
		go func() { _ = b.events.Post(istanbul.RequestEvent{Proposal: blk}) }()
	}
}

// requestEach gives validator i the block blocks[i].
func (s *testSystem) requestEach(blocks []*types.Block) {
	for i, b := range s.backends {
		b, blk := b, blocks[i]
		go func() { _ = b.events.Post(istanbul.RequestEvent{Proposal: blk}) }()
	}
}

// waitCommits waits until each of the given validators committed `count` blocks.
func (s *testSystem) waitCommits(t *testing.T, ids []int, count int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		done := true
		for _, id := range ids {
			if len(s.backends[id].commits()) < count {
				done = false
			}
		}
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, id := range ids {
		t.Logf("validator %d committed %d blocks", id, len(s.backends[id].commits()))
	}
	t.Fatalf("not %d commits within %v", count, within)
}

func allIDs(n int) []int {
	ids := make([]int, n)
	for i := range ids {
		ids[i] = i
	}
	return ids
}

// signedBy signs the message as validator i, the way the core does.
func (s *testSystem) signedBy(t testing.TB, i int, code uint64, payload interface{}, seal []byte) []byte {
	t.Helper()
	enc, err := Encode(payload)
	if err != nil {
		t.Fatal(err)
	}
	b := s.backends[i]
	m := &message{Code: code, Msg: enc, Address: b.address, CommittedSeal: seal}
	if m.CommittedSeal == nil {
		m.CommittedSeal = []byte{}
	}
	data, err := m.PayloadNoSig()
	if err != nil {
		t.Fatal(err)
	}
	if m.Signature, err = b.Sign(data); err != nil {
		t.Fatal(err)
	}
	out, err := m.Payload()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// proposerID is the validator which proposes the given round of the first height.
func (s *testSystem) proposerID(round uint64) int {
	set := s.backends[0].vset.Copy()
	set.CalcProposer(common.Address{}, round)
	for i, b := range s.backends {
		if b.address == set.GetProposer().Address() {
			return i
		}
	}
	panic("no proposer")
}

func newTestValidatorSet(n int) istanbul.ValidatorSet {
	addrs := make([]common.Address, n)
	for i := range addrs {
		k, _ := crypto.GenerateKey()
		addrs[i] = crypto.PubkeyToAddress(k.PublicKey)
	}
	return validator.NewSet(addrs, istanbul.RoundRobin)
}

// hand gives the payload to the core of the validator. In a partial mesh a validator hears a payload of others once.
func (s *testSystem) hand(from, to int, b *testBackend, payload []byte) {
	if s.links != nil && from != to && b.see(payload) {
		return
	}
	s.mu.Lock()
	delay := s.delay
	s.mu.Unlock()
	if delay != nil {
		if d := delay(from, to); d > 0 {
			time.AfterFunc(d, func() { _ = b.events.Post(istanbul.MessageEvent{Payload: payload}) })
			return
		}
	}
	go func() { _ = b.events.Post(istanbul.MessageEvent{Payload: payload}) }()
}

func (b *testBackend) Joining(number uint64, address common.Address) bool { return b.joining[address] }

func (b *testBackend) Evidence(e *Evidence) { b.evidence = append(b.evidence, e) }
