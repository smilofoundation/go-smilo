package core

import (
	"math"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/trie"
)

// asLeader is the justification as a proposer sends it: the message of the highest prepared round first, with its proof,
// the others without theirs.
func (f *justificationFixture) asLeader(rcs [][]byte) [][]byte {
	f.t.Helper()
	var list []*message
	best, bestRound := -1, int64(-1)
	for i, payload := range rcs {
		m := new(message)
		if err := rlp.DecodeBytes(payload, m); err != nil {
			return rcs // not a message: as it is
		}
		var rc *roundChangeMsg
		if m.Code == msgRoundChange && m.Decode(&rc) == nil && rc.Prepared && rc.PreparedRound.Int64() > bestRound {
			best, bestRound = i, rc.PreparedRound.Int64()
		}
		list = append(list, m)
	}
	out := make([][]byte, 0, len(rcs))
	if best >= 0 {
		out = append(out, rcs[best])
	}
	for i, m := range list {
		if i == best {
			continue
		}
		if len(m.Proof) == 0 {
			out = append(out, rcs[i])
			continue
		}
		m.Proof = nil
		payload, err := m.Payload()
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, payload)
	}
	return out
}

// A justification carries one proof, that of the highest prepared round, in its first message, and no block.
func TestJustificationCarriesOneProof(t *testing.T) {
	f := newJustificationFixture(t, 4)
	f.c.current = newRoundState(view(1, 3), f.c.valSet, nil)
	f.c.valSet.CalcProposer(common.Address{}, 3)
	proposer := f.c.valSet.GetProposer().Address()
	preparedIn := func(id int, round int64, block *types.Block) []byte {
		return f.roundChange(id, 3, &roundChangeMsg{Prepared: true, PreparedRound: big.NewInt(round), Proposal: block, Prepares: f.prepares([]int{0, 1, 2}, round, block)})
	}
	nothing := func(id int) []byte { return f.roundChange(id, 3, &roundChangeMsg{}) }
	change := func(payload []byte, edit func(*message)) []byte {
		m := new(message)
		if err := rlp.DecodeBytes(payload, m); err != nil {
			t.Fatal(err)
		}
		edit(m)
		out, err := m.Payload()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	bare := func(payload []byte) []byte { return change(payload, func(m *message) { m.Proof = nil }) }
	check := func(block *types.Block, rcs ...[]byte) error {
		return f.c.checkJustification(&preprepareMsg{View: view(1, 3), Proposal: block, RoundChanges: rcs}, proposer)
	}
	low, high := preparedIn(0, 0, f.a), preparedIn(2, 2, f.b)
	if err := check(f.b, high, bare(low), nothing(1)); err != nil {
		t.Fatalf("as a proposer sends it: %v", err)
	}
	for name, rcs := range map[string][][]byte{
		"a second proof":                 {high, low, nothing(1)},
		"no proof":                       {bare(high), bare(low), nothing(1)},
		"the highest is not first":       {bare(low), high, nothing(1)},
		"the proof of a lower one first": {low, bare(high), nothing(1)},
		"a block":                        {change(high, func(m *message) { m.Block = []byte{1} }), bare(low), nothing(1)},
	} {
		if err := check(f.b, rcs...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The block of a ROUND-CHANGE is the one which was signed, and only a prepared one brings a block.
func TestBlockOfARoundChange(t *testing.T) {
	f := newJustificationFixture(t, 4)
	f.c.current = newRoundState(view(1, 1), f.c.valSet, nil)
	prepared := func() *message {
		m, err := (&roundChangeMsg{View: view(1, 1), Prepared: true, PreparedRound: big.NewInt(0), Proposal: f.a, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)}).message()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	encoded := func(b *types.Block) []byte {
		data, err := rlp.EncodeToBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	handle := func(sender int, m *message) error {
		m.Address = f.sys.backends[sender].address
		_, src := f.c.valSet.GetByAddress(m.Address)
		return f.c.handleRoundChange(m, src)
	}
	nothing, err := (&roundChangeMsg{View: view(1, 1)}).message()
	if err != nil {
		t.Fatal(err)
	}
	nothing.Block = encoded(f.a)
	for name, m := range map[string]*message{
		"no block":                  func() *message { m := prepared(); m.Block = nil; return m }(),
		"another block":             func() *message { m := prepared(); m.Block = encoded(f.b); return m }(),
		"a block, nothing prepared": nothing,
		// the hash says nothing about the seals of the header: the block comes as its proposer made it or not at all
		"the block with seals": func() *message {
			m := prepared()
			header := f.a.Header()
			extra, err := types.ExtractQBFTExtra(header)
			if err != nil {
				t.Fatal(err)
			}
			extra.CommittedSeal = [][]byte{make([]byte, 65)}
			if err := types.SetQBFTExtra(header, extra); err != nil {
				t.Fatal(err)
			}
			m.Block = encoded(f.a.WithSeal(header))
			return m
		}(),
		// with a proof of its own: the message would go into a justification with a hash which its proof does not fit
		"another block and its proof": func() *message {
			m := prepared()
			m.Block, m.Proof = encoded(f.b), f.prepares([]int{0, 1, 2}, 0, f.b)
			return m
		}(),
	} {
		if err := handle(1, m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n := f.c.roundChanges.count(1); n != 0 {
		t.Fatalf("%d messages kept", n)
	}
	if err := handle(1, prepared()); err != nil {
		t.Fatal(err)
	}
	// a second message of the sender for the round, here with another proof, is not passed on
	again := prepared()
	again.Proof = append(again.Proof, again.Proof[0])
	if err := handle(1, again); err != errIgnored {
		t.Fatalf("a second ROUND-CHANGE of the round: %v", err)
	}
	// what goes into a justification has no block
	for _, payload := range [][]byte{f.c.roundChanges.entries(1)[0].bare, f.c.roundChanges.entries(1)[0].proved} {
		m := new(message)
		if err := rlp.DecodeBytes(payload, m); err != nil || len(m.Block) != 0 {
			t.Fatalf("a block of %d bytes in a justification (%v)", len(m.Block), err)
		}
	}
}

// What nobody signs or reads is refused, so nobody can pad a message of another validator: a padded PREPARE would go
// into the proof of an honest validator, whose ROUND-CHANGE would then not fit a message.
func TestPartsOfAMessage(t *testing.T) {
	sys := newTestSystem(4, 1000)
	c := sys.backends[0].engine
	c.valSet = sys.backends[0].vset
	sub := &istanbul.Subject{View: view(1, 0), Digest: common.Hash{1}}
	read := func(code uint64, seal []byte, pad func(*message)) error {
		m := new(message)
		if err := rlp.DecodeBytes(sys.signedBy(t, 1, code, sub, seal), m); err != nil {
			t.Fatal(err)
		}
		if pad != nil {
			pad(m)
		}
		raw, err := m.Payload()
		if err != nil {
			t.Fatal(err)
		}
		return new(message).FromPayload(raw, c.validateFn)
	}
	seal := make([]byte, 65)
	for name, err := range map[string]error{
		"a PREPARE":                 read(msgPrepare, nil, nil),
		"a COMMIT with its seal":    read(msgCommit, seal, nil),
		"a ROUND-CHANGE with parts": read(msgRoundChange, nil, func(m *message) { m.Block, m.Proof = []byte{1}, [][]byte{{1}} }),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"a PREPARE with a block":     read(msgPrepare, nil, func(m *message) { m.Block = []byte{1} }),
		"a PREPARE with a proof":     read(msgPrepare, nil, func(m *message) { m.Proof = [][]byte{{1}} }),
		"a PREPARE with a seal":      read(msgPrepare, seal, nil),
		"a PRE-PREPARE with a seal":  read(msgPreprepare, seal, nil),
		"a ROUND-CHANGE with a seal": read(msgRoundChange, seal, nil),
		"a COMMIT without a seal":    read(msgCommit, nil, nil),
		"a COMMIT with a long seal":  read(msgCommit, make([]byte, 66), nil),
		"a COMMIT with a block":      read(msgCommit, seal, func(m *message) { m.Block = []byte{1} }),
		"an empty entry of a proof":  read(msgRoundChange, nil, func(m *message) { m.Proof = [][]byte{{1}, {}} }),
		"a long entry of a proof":    read(msgRoundChange, nil, func(m *message) { m.Proof = [][]byte{make([]byte, maxProofEntry+1)} }),
		"a long proof": read(msgRoundChange, nil, func(m *message) {
			m.Proof = make([][]byte, maxProofMessages+1)
			for i := range m.Proof {
				m.Proof[i] = []byte{1}
			}
		}),
	} {
		if err != errInvalidMessage {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A signed PREPARE fits an entry of a proof with room to spare, whatever the height and the round.
func TestPrepareFitsAProof(t *testing.T) {
	sys := newTestSystem(4, 1000)
	v := &istanbul.View{Sequence: new(big.Int).SetUint64(math.MaxUint64), Round: new(big.Int).SetUint64(maxRound)}
	raw := sys.signedBy(t, 1, msgPrepare, &istanbul.Subject{View: v, Digest: common.Hash{1}}, nil)
	if len(raw) > maxProofEntry*3/4 {
		t.Fatalf("a PREPARE of %d bytes, an entry holds %d", len(raw), maxProofEntry)
	}
}

// The cap of the backlog of a validator counts every part of its messages.
func TestBacklogCountsTheBlock(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	addr := f.sys.backends[2].address
	_, src := c.valSet.GetByAddress(addr)
	enc, err := Encode(&roundChangeMsg{View: view(5, 1)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		c.storeBacklog(&message{Code: msgRoundChange, Msg: enc, Address: addr, Block: make([]byte, 7<<20)}, src)
	}
	if n := c.backlogs[addr].Size(); n != 2 {
		t.Fatalf("%d messages of 7 MiB kept, the cap is %d bytes", n, maxBacklogBytes)
	}
	// short entries are counted with what they take in memory
	entries := make([][]byte, 1000)
	if n := (&message{Proof: entries}).size(); n < 24*len(entries) {
		t.Fatalf("%d empty entries count as %d bytes", len(entries), n)
	}
}

// A prepared block of the largest size the miner builds survives a round change: no message carries it twice. The network of
// the test loses what the transport would refuse, a message over 10 MiB (eth.MaxMessageSize).
func TestPreparedLargeBlockSurvivesARoundChange(t *testing.T) {
	const limit = 10 << 20
	sys := newTestSystem(4, 30000)
	var mu sync.Mutex
	largest := make(map[uint64]int) // by message code
	sys.setDrop(func(from, to int, msg *message) bool {
		data, err := msg.Payload()
		if err != nil {
			return true
		}
		mu.Lock()
		if len(data) > largest[msg.Code] {
			largest[msg.Code] = len(data)
		}
		mu.Unlock()
		if len(data) > limit {
			return true
		}
		if msg.Code != msgCommit {
			return false
		}
		var sub *istanbul.Subject
		return msg.Decode(&sub) == nil && sub.View.Round.Sign() == 0 // the COMMIT messages of round zero are lost
	})
	sys.start(t)
	blocks := make([]*types.Block, 4)
	for i := range blocks {
		header := makeBlockBy(1, uint64(i+1), sys.backends[i].address).Header()
		tx := types.NewTransaction(uint64(i), common.Address{2}, common.Big1, 21000, common.Big1, make([]byte, 7<<20))
		blocks[i] = types.NewBlock(header, &types.Body{Transactions: types.Transactions{tx}}, nil, trie.NewStackTrie(nil))
	}
	sys.requestEach(blocks)
	sys.waitCommits(t, allIDs(4), 1, 150*time.Second)
	for i, b := range sys.backends {
		if c := b.commits()[0]; c.proposal.Hash() != blocks[sys.proposerID(0)].Hash() || c.round == 0 {
			t.Fatalf("validator %d committed %v in round %d", i, c.proposal.Hash(), c.round)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("largest messages: PRE-PREPARE %d, ROUND-CHANGE %d", largest[msgPreprepare], largest[msgRoundChange])
}
