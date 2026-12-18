package core

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul/validator"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Five nodes: four validators at height 1, the fifth joins at height 2, the first leaves at height 4. Every height is
// decided with the seals of a quorum of its own validators, and a node which is not one sends nothing for it.
func TestValidatorsChangeBetweenHeights(t *testing.T) {
	sys := newTestSystem(5, 2000)
	members := func(number uint64) []int {
		switch {
		case number < 2:
			return []int{0, 1, 2, 3}
		case number < 4:
			return []int{0, 1, 2, 3, 4}
		}
		return []int{1, 2, 3, 4}
	}
	sys.setOf = func(number uint64) istanbul.ValidatorSet {
		var addrs []common.Address
		for _, i := range members(number) {
			addrs = append(addrs, sys.backends[i].address)
		}
		return validator.NewSet(addrs, istanbul.RoundRobin)
	}
	var mu sync.Mutex
	var strays []string
	sys.setDrop(func(from, to int, msg *message) bool {
		view := viewOf(msg)
		if view == nil {
			return false
		}
		if _, v := sys.setOf(view.Sequence.Uint64()).GetByAddress(msg.Address); v == nil {
			mu.Lock()
			strays = append(strays, msg.Address.Hex())
			mu.Unlock()
		}
		return false
	})
	sys.start(t)
	all := allIDs(5)
	for h := int64(1); h <= 5; h++ {
		sys.request(h)
		sys.waitCommits(t, all, int(h), 20*time.Second)
	}
	for i, b := range sys.backends {
		for _, c := range b.commits() {
			number := c.proposal.Number().Uint64()
			set := sys.setOf(number)
			if len(c.seals) < quorumSize(set.Size()) {
				t.Fatalf("validator %d: block %d has %d seals of %d validators", i, number, len(c.seals), set.Size())
			}
			data, _ := sealData(c.proposal, view(int64(number), int64(c.round)).Round)
			for _, seal := range c.seals {
				addr, err := types.GetSignatureAddress(data, seal)
				if err != nil {
					t.Fatal(err)
				}
				if _, v := set.GetByAddress(addr); v == nil {
					t.Fatalf("validator %d: a seal of block %d from a node which is not a validator of it", i, number)
				}
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(strays) > 0 {
		t.Fatalf("%d messages of nodes which were not validators, the first: %s", len(strays), strays[0])
	}
}

// A node which is not a validator of the height sends nothing; a message of the next height from somebody who is not a
// validator yet is kept.
func TestStrangers(t *testing.T) {
	f := newJustificationFixture(t, 4)
	var sent atomic.Int32
	f.sys.setDrop(func(from, to int, msg *message) bool { sent.Add(1); return true })
	payload, _ := Encode(&istanbul.Subject{View: view(1, 1), Digest: f.a.Hash()})
	address := f.c.address
	f.c.address = common.Address{9}
	f.c.broadcast(&message{Code: msgPrepare, Msg: payload})
	if got := sent.Load(); got != 0 {
		t.Fatalf("%d messages of a node which is not a validator", got)
	}
	f.c.address = address
	f.c.broadcast(&message{Code: msgPrepare, Msg: payload})
	if sent.Load() == 0 {
		t.Fatal("a validator sent nothing")
	}

	key, _ := crypto.GenerateKey()
	signer := key // who signs what says it is from key
	from := func(seq int64) []byte {
		body, _ := Encode(&istanbul.Subject{View: view(seq, 0), Digest: f.a.Hash()})
		msg := &message{Code: msgPrepare, Msg: body, Address: crypto.PubkeyToAddress(key.PublicKey), CommittedSeal: []byte{}}
		data, err := msg.PayloadNoSig()
		if err != nil {
			t.Fatal(err)
		}
		msg.Signature, err = crypto.Sign(crypto.Keccak256(data), signer)
		if err != nil {
			t.Fatal(err)
		}
		out, err := msg.Payload()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	expectKept := func(what string, payload []byte, want int) {
		t.Helper()
		if err := f.c.handleMsg(payload); err == nil {
			t.Fatalf("%s: a message of a stranger was handled", what)
		}
		if got := len(f.c.early.Take()); got != want {
			t.Fatalf("%s: %d messages kept, want %d", what, got, want)
		}
	}
	expectKept("no open vote to add it", from(2), 0)
	f.sys.backends[0].joining = map[common.Address]bool{crypto.PubkeyToAddress(key.PublicKey): true}
	signer, _ = crypto.GenerateKey()
	expectKept("signed by another key", from(2), 0)
	signer = key
	// nor one with a part which nobody signs: it would fill the room of the messages which are kept
	padded := new(message)
	if err := rlp.DecodeBytes(from(2), padded); err != nil {
		t.Fatal(err)
	}
	padded.Block = make([]byte, 1024)
	raw, err := padded.Payload()
	if err != nil {
		t.Fatal(err)
	}
	expectKept("a part which nobody signs", raw, 0)
	for seq, want := range map[int64]int{1: 0, 2: 1, 3: 0} {
		if err := f.c.handleMsg(from(seq)); err == nil {
			t.Fatalf("height %d: a message of a stranger was handled", seq)
		}
		if got := len(f.c.early.Take()); got != want {
			t.Fatalf("height %d: %d messages kept, want %d", seq, got, want)
		}
	}

	// what is kept is looked at again when the next height starts
	kept := from(2)
	if err := f.c.handleMsg(kept); err == nil {
		t.Fatal("handled")
	}
	b := f.sys.backends[0]
	sub := b.events.Subscribe(istanbul.MessageEvent{})
	defer sub.Unsubscribe()
	if !b.adopt(committedBlock{proposal: f.a}) {
		t.Fatal("height 1 was not adopted")
	}
	f.c.startNewRound(common.Big0)
	defer f.c.stopTimer()
	select {
	case ev := <-sub.Chan():
		if got := ev.Data.(istanbul.MessageEvent).Payload; !bytes.Equal(got, kept) {
			t.Fatalf("another message: %x", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the kept message was not looked at again")
	}
}
