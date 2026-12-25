package jevid

import (
	"crypto/ecdsa"
	"encoding/json"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb/memorydb"
	"go-smilo/src/blockchain/smilobft/params"
)

var chainID = big.NewInt(2017)

type net struct {
	keys    []*ecdsa.PrivateKey
	vals    []common.Address
	secrets []blst.SecretKey
	bls     map[common.Address]params.BLSKey
	genesis common.Hash
}

func newNet(t testing.TB, n int) *net {
	g := &net{bls: map[common.Address]params.BLSKey{}, genesis: common.HexToHash("0x1234")}
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		require.NoError(t, err)
		a := crypto.PubkeyToAddress(k.PublicKey)
		s, err := blst.RandKey()
		require.NoError(t, err)
		key, proof := blscert.Prove(chainID, a, s)
		g.keys, g.vals, g.secrets = append(g.keys, k), append(g.vals, a), append(g.secrets, s)
		g.bls[a] = params.BLSKey{Key: key, Proof: proof}
	}
	return g
}

// signVote is the vote of validator i: the BLS signature of a chain with keys, the ECDSA one of the validator otherwise (the host signs)
func (g *net) signVote(t testing.TB, i int, round uint64, hash common.Hash, bls bool) []byte {
	if bls {
		return g.certifier(t, i, true).SignVote(round, hash)
	}
	sig, err := crypto.Sign(types.JolteonVoteHash(round, hash).Bytes(), g.keys[i])
	require.NoError(t, err)
	return sig
}

// certifier of validator i in the form of the chain
func (g *net) certifier(t testing.TB, i int, bls bool) *jcert.Certifier {
	keys := map[common.Address]params.BLSKey(nil)
	if bls {
		keys = g.bls
	}
	c, err := jcert.New(g.vals, g.genesis, "test", chainID, keys, g.vals[i], g.secrets[i])
	require.NoError(t, err)
	return c
}

// resolver: every block has the window of the network; leader of round r is vals[r%n]
func (g *net) resolver(t testing.TB, bls bool) Resolver {
	w := Window{Certs: g.certifier(t, 0, bls),
		Has:    func(a common.Address) bool { return slicesContains(g.vals, a) },
		Leader: func(r uint64) common.Address { return g.vals[r%uint64(len(g.vals))] }}
	return Resolver{Of: func(common.Hash) (Window, bool) { return w, true }, After: func(common.Hash) (Window, bool) { return w, true }}
}

func slicesContains(l []common.Address, a common.Address) bool {
	for _, x := range l {
		if x == a {
			return true
		}
	}
	return false
}

// block of the round, sealed by validator i, with another time for another block
func (g *net) header(t testing.TB, i int, round uint64, time uint64, tail ...byte) *types.Header {
	h := &types.Header{Number: big.NewInt(5), ParentHash: common.HexToHash("0xabcd"), Coinbase: g.vals[i], Time: time,
		Difficulty: big.NewInt(1), Extra: make([]byte, types.BFTExtraVanity)}
	extra := &types.JolteonExtra{Round: round, QC: &types.JolteonQC{Round: round - 1, Hash: h.ParentHash}}
	require.NoError(t, types.SetJolteonExtra(h, extra))
	seal, err := types.JolteonSealHash(h)
	require.NoError(t, err)
	extra.Seal, err = crypto.Sign(seal.Bytes(), g.keys[i])
	require.NoError(t, err)
	require.NoError(t, types.SetJolteonExtra(h, extra))
	return h
}

func enc(t testing.TB, v interface{}) []byte {
	b, err := rlp.EncodeToBytes(v)
	require.NoError(t, err)
	return b
}

func (g *net) proposal(t testing.TB, i int, round uint64) *Evidence {
	a, b := g.header(t, i, round, 1), g.header(t, i, round, 2)
	return &Evidence{Kind: KindProposal, Round: round, Validators: []common.Address{g.vals[i]}, Hashes: [2]common.Hash{a.Hash(), b.Hash()},
		Headers: [2]hexutil.Bytes{enc(t, a), enc(t, b)}}
}

func (g *net) vote(t testing.TB, i int, round uint64, bls bool) *Evidence {
	h := [2]common.Hash{{1}, {2}}
	return &Evidence{Kind: KindVote, Round: round, Validators: []common.Address{g.vals[i]}, Hashes: h,
		Sigs: [2]hexutil.Bytes{g.signVote(t, i, round, h[0], bls), g.signVote(t, i, round, h[1], bls)}}
}

func (g *net) qc(t testing.TB, round uint64, hash common.Hash, bls bool, who ...int) *types.JolteonQC {
	votes := map[common.Address][]byte{}
	for _, i := range who {
		votes[g.vals[i]] = g.signVote(t, i, round, hash, bls)
	}
	qc, err := g.certifier(t, 0, bls).BuildQC(round, hash, votes)
	require.NoError(t, err)
	return qc
}

func (g *net) certificate(t testing.TB, round uint64, bls bool, a, b []int) *Evidence {
	h := [2]common.Hash{{1}, {2}}
	q := [2]*types.JolteonQC{g.qc(t, round, h[0], bls, a...), g.qc(t, round, h[1], bls, b...)}
	sa, err := g.certifier(t, 0, bls).QCSigners(q[0])
	require.NoError(t, err)
	sb, err := g.certifier(t, 0, bls).QCSigners(q[1])
	require.NoError(t, err)
	return &Evidence{Kind: KindCertificate, Round: round, Validators: Both(sa, sb), Hashes: h, QCs: [2]hexutil.Bytes{enc(t, q[0]), enc(t, q[1])}}
}

func TestProposalEvidence(t *testing.T) {
	g := newNet(t, 4)
	r := g.resolver(t, false)
	e := g.proposal(t, 1, 5) // 5%4 == 1: validator 1 leads round 5
	require.NoError(t, e.Check(r))

	bad := map[string]func(e *Evidence){
		"the same block twice": func(e *Evidence) { e.Headers[1], e.Hashes[1] = e.Headers[0], e.Hashes[0] },
		"another round":        func(e *Evidence) { e.Round = 6 },
		"a validator which did not sign": func(e *Evidence) {
			e.Validators = []common.Address{g.vals[2]}
		},
		"a hash which is not the header's": func(e *Evidence) { e.Hashes[1] = common.Hash{9} },
		"no validator":                     func(e *Evidence) { e.Validators = nil },
		"two validators":                   func(e *Evidence) { e.Validators = append(e.Validators, g.vals[2]) },
		"a header which does not decode":   func(e *Evidence) { e.Headers[0] = []byte{1, 2, 3} },
		"the wrong kind":                   func(e *Evidence) { e.Kind = "timeout" },
	}
	for name, mutate := range bad {
		c := *e
		mutate(&c)
		assert.Error(t, c.Check(r), name)
	}

	// the leader of the round is another validator: nobody is accused of proposing out of turn twice
	other := g.proposal(t, 1, 6) // 6%4 == 2
	assert.Error(t, other.Check(r), "not the leader of the round")
}

// A second encoding of one block (a trailing empty field) has the same seal hash and another header hash: not a fault.
func TestProposalEvidenceNeedsTwoSeals(t *testing.T) {
	g := newNet(t, 4)
	r := g.resolver(t, false)
	a := g.header(t, 1, 5, 1)
	b := types.CopyHeader(a)
	b.Extra = append(append([]byte{}, a.Extra...), 0xc0) // an extra item in the list would be decoded
	// make it a longer list with the same fields
	payload := a.Extra[types.BFTExtraVanity:]
	require.True(t, payload[0] >= 0xc0)
	var list []byte
	if payload[0] >= 0xf8 {
		l := int(payload[0] - 0xf7)
		list = payload[1+l:]
	} else {
		list = payload[1:]
	}
	list = append(append([]byte{}, list...), 0xc0)
	var head []byte
	if len(list) < 56 {
		head = []byte{0xc0 + byte(len(list))}
	} else {
		head = []byte{0xf8, byte(len(list))}
	}
	b.Extra = append(append([]byte{}, a.Extra[:types.BFTExtraVanity]...), append(head, list...)...)
	require.NotEqual(t, a.Hash(), b.Hash())
	sa, err := types.JolteonSealHash(a)
	require.NoError(t, err)
	sb, err := types.JolteonSealHash(b)
	require.NoError(t, err)
	require.Equal(t, sa, sb, "same content, same seal hash")
	e := &Evidence{Kind: KindProposal, Round: 5, Validators: []common.Address{g.vals[1]}, Hashes: [2]common.Hash{a.Hash(), b.Hash()},
		Headers: [2]hexutil.Bytes{enc(t, a), enc(t, b)}}
	assert.Error(t, e.Check(r))
	_, _, _, err = Sealed(b)
	assert.Error(t, err, "not a canonical extra")
}

func TestVoteEvidence(t *testing.T) {
	for _, bls := range []bool{false, true} {
		g := newNet(t, 4)
		r := g.resolver(t, bls)
		e := g.vote(t, 2, 7, bls)
		require.NoError(t, e.Check(r), "bls=%v", bls)

		bad := map[string]func(e *Evidence){
			"the same block twice": func(e *Evidence) { e.Hashes[1], e.Sigs[1] = e.Hashes[0], e.Sigs[0] },
			"another round":        func(e *Evidence) { e.Round = 8 },
			"another validator":    func(e *Evidence) { e.Validators = []common.Address{g.vals[3]} },
			"a signature of another block": func(e *Evidence) {
				e.Sigs[1] = e.Sigs[0]
			},
			"a junk signature": func(e *Evidence) { e.Sigs[1] = make([]byte, len(e.Sigs[1])) },
			"round 0":          func(e *Evidence) { e.Round = 0 },
		}
		for name, mutate := range bad {
			c := *e
			mutate(&c)
			assert.Error(t, c.Check(r), "%s (bls=%v)", name, bls)
		}
		// a validator outside the window
		w := g.resolver(t, bls)
		outside := Resolver{Of: func(h common.Hash) (Window, bool) {
			x, ok := w.Of(h)
			x.Has = func(common.Address) bool { return false }
			return x, ok
		}}
		assert.Error(t, e.Check(outside), "not in the window (bls=%v)", bls)
		// the block of the second vote is not known
		unknown := Resolver{Of: func(h common.Hash) (Window, bool) {
			if h == e.Hashes[1] {
				return Window{}, false
			}
			return w.Of(h)
		}}
		assert.Error(t, e.Check(unknown), "a block the node does not have (bls=%v)", bls)
	}
}

func TestCertificateEvidence(t *testing.T) {
	for _, bls := range []bool{false, true} {
		g := newNet(t, 4)
		r := g.resolver(t, bls)
		e := g.certificate(t, 9, bls, []int{0, 1, 2}, []int{1, 2, 3})
		require.Len(t, e.Validators, 2)
		require.NoError(t, e.Check(r), "bls=%v", bls)

		bad := map[string]func(e *Evidence){
			"a validator more":  func(e *Evidence) { e.Validators = append(e.Validators, g.vals[0]) },
			"a validator less":  func(e *Evidence) { e.Validators = e.Validators[:1] },
			"another round":     func(e *Evidence) { e.Round = 10 },
			"the same QC twice": func(e *Evidence) { e.QCs[1], e.Hashes[1] = e.QCs[0], e.Hashes[0] },
			"a QC which is not for the hash": func(e *Evidence) {
				e.Hashes[1] = common.Hash{7}
			},
		}
		for name, mutate := range bad {
			c := *e
			mutate(&c)
			assert.Error(t, c.Check(r), "%s (bls=%v)", name, bls)
		}
		// a quorum of 8 is 6: two of them share at least 4
		g8 := newNet(t, 8)
		two := g8.certificate(t, 3, bls, []int{0, 1, 2, 3, 4, 5}, []int{4, 5, 6, 7, 0, 1})
		require.Len(t, two.Validators, 4)
		require.NoError(t, two.Check(g8.resolver(t, bls)))
	}
}

func TestEvidenceJSON(t *testing.T) {
	g := newNet(t, 4)
	r := g.resolver(t, true)
	for _, e := range []*Evidence{g.proposal(t, 1, 5), g.vote(t, 2, 7, true), g.certificate(t, 9, true, []int{0, 1, 2}, []int{1, 2, 3})} {
		data, err := json.Marshal(e)
		require.NoError(t, err)
		var back Evidence
		require.NoError(t, json.Unmarshal(data, &back))
		assert.NoError(t, back.Check(r), e.Kind)
	}
}

func TestStore(t *testing.T) {
	db := memorydb.New()
	s := NewStore(db, []byte("k"), log.New())
	a, b := common.Address{1}, common.Address{2}
	mk := func(v common.Address, round uint64) *Evidence {
		return &Evidence{Kind: KindVote, Round: round, Validators: []common.Address{v}}
	}
	assert.True(t, s.Wanted(KindVote, 1, []common.Address{a}))
	assert.True(t, s.Add(mk(a, 1)))
	assert.False(t, s.Add(mk(a, 1)), "the same")
	assert.False(t, s.Wanted(KindVote, 1, []common.Address{a}))
	for r := uint64(2); r <= MaxEvidencePerValidator; r++ {
		assert.True(t, s.Add(mk(a, r)))
	}
	assert.False(t, s.Wanted(KindVote, 99, []common.Address{a}), "a has its share")
	assert.False(t, s.Add(mk(a, 99)))
	assert.True(t, s.Add(mk(b, 1)), "another validator is not pushed out")
	assert.Len(t, s.All(), MaxEvidencePerValidator+1)

	// the share of a certificate which names many: kept while one of them has room
	multi := &Evidence{Kind: KindCertificate, Round: 5, Validators: []common.Address{a, b}}
	assert.True(t, s.Add(multi))

	s.Close()
	again := NewStore(db, []byte("k"), log.New())
	assert.Len(t, again.All(), MaxEvidencePerValidator+2, "what was added is stored")
	assert.True(t, again.Add(mk(b, 50)), "a store which was closed can be used again")
	again.Close()
	assert.Len(t, NewStore(db, []byte("k"), log.New()).All(), MaxEvidencePerValidator+3)
}

func TestStoreGlobalBound(t *testing.T) {
	s := NewStore(memorydb.New(), []byte("k"), log.New())
	heavy := common.Address{0xaa}
	for r := uint64(1); r <= MaxEvidencePerValidator; r++ {
		require.True(t, s.Add(&Evidence{Kind: KindVote, Round: r, Validators: []common.Address{heavy}}))
	}
	// many validators one entry each: past the bound, the validator with most entries loses its oldest
	for i := 0; i < MaxEvidence; i++ {
		s.Add(&Evidence{Kind: KindVote, Round: 1000, Validators: []common.Address{{0xbb, byte(i), byte(i >> 8)}}})
	}
	all := s.All()
	assert.Len(t, all, MaxEvidence)
	n := 0
	for _, e := range all {
		if e.Validators[0] == heavy {
			n++
		}
	}
	assert.Less(t, n, MaxEvidencePerValidator, "the validator with most entries lost the oldest ones first")
}

// What Check refuses: more than one validator named on a vote, round 0, the genesis, a seal which is not the coinbase's.
func TestEvidenceRefuses(t *testing.T) {
	g := newNet(t, 4)
	r := g.resolver(t, false)

	v := g.vote(t, 1, 5, false)
	require.NoError(t, v.Check(r))
	two := *v
	two.Validators = []common.Address{g.vals[1], g.vals[2]}
	assert.Error(t, two.Check(r), "a vote names the one validator which signed both")

	zero := *g.vote(t, 1, 0, false) // signed for round 0
	assert.Error(t, zero.Check(r), "round 0")

	// a header of validator 2 which names validator 1 as the coinbase: the seal is not the coinbase's
	h := g.header(t, 1, 5, 1)
	h.Coinbase = g.vals[2]
	_, _, _, err := Sealed(h)
	assert.Error(t, err)
	// the genesis
	genesis := g.header(t, 1, 5, 1)
	genesis.Number = big.NewInt(0)
	_, _, _, err = Sealed(genesis)
	assert.Error(t, err)
	_, _, _, err = Sealed(nil)
	assert.Error(t, err)
}

// The windows of the two blocks are not the same one: each block is checked against its own. A validator which is not in the window
// of one of the blocks is not accused, and a proposal is checked against the window after its parent.
func TestEvidenceUsesTheWindowOfEachBlock(t *testing.T) {
	g := newNet(t, 6)
	build := func(list []common.Address) Window {
		c, err := jcert.New(list, g.genesis, "test", chainID, nil, list[0], nil)
		require.NoError(t, err)
		return Window{Certs: c, Has: func(a common.Address) bool { return slicesContains(list, a) },
			Leader: func(r uint64) common.Address { return list[r%uint64(len(list))] }}
	}
	a, b := build(g.vals[0:4]), build(g.vals[2:6])
	h := [2]common.Hash{{1}, {2}}
	resolve := func(of0, of1 Window) Resolver {
		return Resolver{Of: func(x common.Hash) (Window, bool) {
			if x == h[0] {
				return of0, true
			}
			return of1, true
		}, After: func(common.Hash) (Window, bool) { return of0, true }}
	}
	qc := func(w Window, hash common.Hash, who ...int) *types.JolteonQC {
		votes := map[common.Address][]byte{}
		for _, i := range who {
			votes[g.vals[i]] = g.signVote(t, i, 7, hash, false)
		}
		q, err := w.Certs.BuildQC(7, hash, votes)
		require.NoError(t, err)
		return q
	}
	q := [2]*types.JolteonQC{qc(a, h[0], 1, 2, 3), qc(b, h[1], 2, 3, 4)}
	sa, err := a.Certs.QCSigners(q[0])
	require.NoError(t, err)
	sb, err := b.Certs.QCSigners(q[1])
	require.NoError(t, err)
	both := Both(sa, sb)
	require.Equal(t, Both([]common.Address{g.vals[2], g.vals[3]}, []common.Address{g.vals[2], g.vals[3]}), both)
	e := &Evidence{Kind: KindCertificate, Round: 7, Validators: both, Hashes: h, QCs: [2]hexutil.Bytes{enc(t, q[0]), enc(t, q[1])}}
	assert.NoError(t, e.Check(resolve(a, b)), "each QC against the window of its block")
	assert.Error(t, e.Check(resolve(a, a)), "the QC of the second block is not one of the first window")
	assert.Error(t, e.Check(resolve(b, b)), "the QC of the first block is not one of the second window")

	// a vote of validator 4, which is in the window of the second block only: not evidence
	vote := &Evidence{Kind: KindVote, Round: 7, Validators: []common.Address{g.vals[4]}, Hashes: h,
		Sigs: [2]hexutil.Bytes{g.signVote(t, 4, 7, h[0], false), g.signVote(t, 4, 7, h[1], false)}}
	assert.Error(t, vote.Check(resolve(a, b)), "validator 4 was not a validator of the first block")
	assert.NoError(t, vote.Check(resolve(b, b)))

	// the proposal: the leader of round 5 among the validators after the parent; the window of the block itself says another one
	prop := g.proposal(t, 1, 5) // validator 1 leads round 5 of the six: 5%6 is 5, so build with a window of four where 5%4 == 1
	after := build(g.vals[0:4])
	other := build(g.vals[2:6]) // there 5%4 == 1 is vals[3]
	assert.NoError(t, prop.Check(Resolver{Of: func(common.Hash) (Window, bool) { return other, true }, After: func(common.Hash) (Window, bool) { return after, true }}))
	assert.Error(t, prop.Check(Resolver{Of: func(common.Hash) (Window, bool) { return after, true }, After: func(common.Hash) (Window, bool) { return other, true }}),
		"the window after the parent decides who leads")
}

// slowDB blocks the first Put until it is let go.
type slowDB struct {
	*memorydb.Database
	mu      sync.Mutex
	puts    int
	entered chan struct{}
	release chan struct{}
}

func (d *slowDB) Put(key, value []byte) error {
	d.mu.Lock()
	d.puts++
	first := d.puts == 1
	d.mu.Unlock()
	if first {
		close(d.entered)
		<-d.release
	}
	return d.Database.Put(key, value)
}

// A write which is slow does not end up over the one which came after it: the last list is the one on disk.
func TestStoreWritesInOrder(t *testing.T) {
	db := &slowDB{Database: memorydb.New(), entered: make(chan struct{}), release: make(chan struct{})}
	s := NewStore(db, []byte("k"), log.New())
	a := common.Address{1}
	mk := func(r uint64) *Evidence { return &Evidence{Kind: KindVote, Round: r, Validators: []common.Address{a}} }
	require.True(t, s.Add(mk(1)))
	go s.flush() // the write of the timer, which waits in the database
	<-db.entered
	require.True(t, s.Add(mk(2)))
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
		t.Fatal("the last write did not wait for the one in the database")
	case <-time.After(100 * time.Millisecond):
	}
	close(db.release)
	<-done
	assert.Len(t, NewStore(db.Database, []byte("k"), log.New()).All(), 2, "the list of two is the one on disk")
}

// An entry with huge headers is not kept: 256 of them are not one database value which is written every second.
func TestStoreEntrySize(t *testing.T) {
	s := NewStore(memorydb.New(), []byte("k"), log.New())
	big := &Evidence{Kind: KindProposal, Round: 1, Validators: []common.Address{{1}}, Headers: [2]hexutil.Bytes{make([]byte, MaxEntryBytes), make([]byte, 1)}}
	assert.False(t, s.Add(big))
	big.Headers[0] = make([]byte, MaxEntryBytes-1)
	assert.True(t, s.Add(big))
}
