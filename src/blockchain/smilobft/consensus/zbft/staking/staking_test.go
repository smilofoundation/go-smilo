package staking

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// memState is a state which the staking can use in a test: a map for the storage and a nonce.
type memState struct {
	storage map[common.Hash]common.Hash
	nonce   uint64
}

// requireIs is require.ErrorIs (the vendored testify has not got it).
func requireIs(t *testing.T, err, target error) {
	t.Helper()
	require.True(t, errors.Is(err, target), "got %v, want %v", err, target)
}

func newMem() *memState { return &memState{storage: map[common.Hash]common.Hash{}} }

func (m *memState) GetState(_ common.Address, k common.Hash) common.Hash { return m.storage[k] }
func (m *memState) SetState(_ common.Address, k, v common.Hash) {
	if v == (common.Hash{}) {
		delete(m.storage, k)
		return
	}
	m.storage[k] = v
}
func (m *memState) GetNonce(common.Address) uint64      { return m.nonce }
func (m *memState) SetNonce(_ common.Address, n uint64) { m.nonce = n }

var testParams = &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 3}

type actor struct {
	addr   common.Address
	key    []byte
	secret blst.SecretKey
	enode  string
}

func newActor(t *testing.T, i int) actor {
	nk, err := crypto.GenerateKey()
	require.NoError(t, err)
	sk, err := blst.RandKey()
	require.NoError(t, err)
	url := enode.AppendConsensusEndpoint("127.0.0.1", fmt.Sprint(30000+i), enode.NewV4(&nk.PublicKey, net.ParseIP("127.0.0.1"), 31000+i, 31000+i).URLv4())
	return actor{addr: crypto.PubkeyToAddress(nk.PublicKey), key: sk.PublicKey().Marshal(), secret: sk, enode: url}
}

func (a actor) pop(p *Params) []byte {
	return a.secret.POPProof(POPMessage(p.ChainID, a.addr, a.key)).Marshal()
}

func (a actor) bond(t *testing.T, db StateDB, p *Params, seats int64) error {
	return Bond(db, p, a.addr, big.NewInt(seats*1000), a.key, a.pop(p), a.enode)
}

func coins(db StateDB) (bonded, unbonding int64) {
	t := ReadTotals(db)
	return t.Bonded.Int64(), t.Unbonding.Int64()
}

func TestBondFirstAndFurther(t *testing.T) {
	db := newMem()
	a := newActor(t, 0)
	require.NoError(t, a.bond(t, db, testParams, 3))
	require.Equal(t, uint64(3), Seats(db, a.addr))
	require.Equal(t, a.key, KeyOf(db, a.addr))
	require.Equal(t, a.enode, EnodeOf(db, a.addr))
	require.Equal(t, uint64(1), db.nonce, "the account has a nonce: the clearing of empty accounts does not take it")
	b, u := coins(db)
	require.Equal(t, int64(3000), b)
	require.Zero(t, u)
	require.Equal(t, uint64(1), ActiveStakers(db))
	// a further bond: seats only, no key, no proof, no enode
	require.NoError(t, Bond(db, testParams, a.addr, big.NewInt(2000), nil, nil, ""))
	require.Equal(t, uint64(5), Seats(db, a.addr))
	require.Equal(t, uint64(1), ActiveStakers(db))
	// with a key it is refused
	requireIs(t, Bond(db, testParams, a.addr, big.NewInt(1000), a.key, a.pop(testParams), a.enode), ErrKeyGiven)
}

func TestBondRefusals(t *testing.T) {
	db := newMem()
	a, other := newActor(t, 0), newActor(t, 1)
	pop := a.pop(testParams)
	for name, err := range map[string]error{
		"zero value":        Bond(db, testParams, a.addr, big.NewInt(0), a.key, pop, a.enode),
		"half a seat":       Bond(db, testParams, a.addr, big.NewInt(1500), a.key, pop, a.enode),
		"negative":          Bond(db, testParams, a.addr, big.NewInt(-1000), a.key, pop, a.enode),
		"nil":               Bond(db, testParams, a.addr, nil, a.key, pop, a.enode),
		"no key":            Bond(db, testParams, a.addr, big.NewInt(1000), nil, nil, ""),
		"short key":         Bond(db, testParams, a.addr, big.NewInt(1000), a.key[:40], pop, a.enode),
		"key of zeros":      Bond(db, testParams, a.addr, big.NewInt(1000), make([]byte, 48), pop, a.enode),
		"proof of another":  Bond(db, testParams, a.addr, big.NewInt(1000), a.key, other.pop(testParams), a.enode),
		"proof for another": Bond(db, testParams, other.addr, big.NewInt(1000), a.key, pop, a.enode),
		"zero proof":        Bond(db, testParams, a.addr, big.NewInt(1000), a.key, make([]byte, 96), a.enode),
		"no enode":          Bond(db, testParams, a.addr, big.NewInt(1000), a.key, pop, ""),
		"host name":         Bond(db, testParams, a.addr, big.NewInt(1000), a.key, pop, "enode://"+fmt.Sprintf("%x", crypto.FromECDSAPub(&mustKey(t).PublicKey)[1:])+"@127.0.0.1:30303?acn=example.com:30001"),
	} {
		require.Error(t, err, name)
	}
	require.Zero(t, Seats(db, a.addr))
	b, _ := coins(db)
	require.Zero(t, b, "a refused bond leaves nothing")
	// the proof is for chain 1337: on another chain it does not hold
	otherChain := *testParams
	otherChain.ChainID = big.NewInt(1)
	requireIs(t, Bond(db, &otherChain, a.addr, big.NewInt(1000), a.key, pop, a.enode), ErrBadPOP)
	// a key registered by one staker is not registered by another, also after the first has no seats
	require.NoError(t, a.bond(t, db, testParams, 1))
	thief := actor{addr: other.addr, key: a.key, secret: a.secret, enode: other.enode}
	requireIs(t, Bond(db, testParams, thief.addr, big.NewInt(1000), thief.key, thief.pop(testParams), thief.enode), ErrKeyUsed)
}

func mustKey(t *testing.T) *ecdsa.PrivateKey {
	k, err := crypto.GenerateKey()
	require.NoError(t, err)
	return k
}

func TestUnbondAndClaim(t *testing.T) {
	db := newMem()
	actors := make([]actor, 5)
	for i := range actors {
		actors[i] = newActor(t, i)
		require.NoError(t, actors[i].bond(t, db, testParams, int64(i+1)))
	}
	a := actors[4] // 5 seats
	// more than it has
	requireIs(t, Unbond(db, testParams, a.addr, 6, 10), ErrNoSeats)
	requireIs(t, Unbond(db, testParams, a.addr, 0, 10), ErrNoSeats)
	require.NoError(t, Unbond(db, testParams, a.addr, 2, 10))
	require.Equal(t, uint64(3), Seats(db, a.addr))
	bonded, unbonding := coins(db)
	require.Equal(t, int64(15000-2000), bonded)
	require.Equal(t, int64(2000), unbonding)
	// not due yet
	_, _, err := Claim(db, testParams, a.addr, 109)
	requireIs(t, err, ErrNothingToClaim)
	amount, n, err := Claim(db, testParams, a.addr, 110)
	require.NoError(t, err)
	require.Equal(t, int64(2000), amount.Int64())
	require.Equal(t, uint64(1), n)
	_, unbonding = coins(db)
	require.Zero(t, unbonding)
	_, _, err = Claim(db, testParams, a.addr, 1000)
	requireIs(t, err, ErrNothingToClaim)
	// two entries, claimed together, oldest first
	require.NoError(t, Unbond(db, testParams, a.addr, 1, 200))
	require.NoError(t, Unbond(db, testParams, a.addr, 1, 250))
	require.Equal(t, uint64(2), QueueLen(db, a.addr))
	amount, n, err = Claim(db, testParams, a.addr, 310)
	require.NoError(t, err)
	require.Equal(t, int64(1000), amount.Int64(), "only the first entry is due at 310")
	require.Equal(t, uint64(1), n)
	amount, _, err = Claim(db, testParams, a.addr, 400)
	require.NoError(t, err)
	require.Equal(t, int64(1000), amount.Int64())
	require.Zero(t, QueueLen(db, a.addr))
}

func TestCommitteeFloorAndQueueLimit(t *testing.T) {
	db := newMem()
	actors := make([]actor, 4)
	for i := range actors {
		actors[i] = newActor(t, i)
		require.NoError(t, actors[i].bond(t, db, testParams, 2))
	}
	// four stakers: one of them leaving entirely would leave three
	requireIs(t, Unbond(db, testParams, actors[0].addr, 2, 5), ErrCommitteeFloor)
	// part of the seats can go
	require.NoError(t, Unbond(db, testParams, actors[0].addr, 1, 5))
	// a fifth staker lets one leave
	e := newActor(t, 9)
	require.NoError(t, e.bond(t, db, testParams, 1))
	require.NoError(t, Unbond(db, testParams, actors[1].addr, 2, 5))
	require.Equal(t, uint64(4), ActiveStakers(db))
	// a sole staker can not leave
	solo := newMem()
	s := newActor(t, 0)
	require.NoError(t, s.bond(t, solo, testParams, 4))
	requireIs(t, Unbond(solo, testParams, s.addr, 4, 1), ErrCommitteeFloor)
	// the queue is bounded
	for i := 0; i < MaxQueue; i++ {
		require.NoError(t, Unbond(solo, testParams, s.addr, 1, uint64(i)))
		if i == 2 {
			break
		}
	}
	bigState := newMem()
	b := newActor(t, 0)
	require.NoError(t, Bond(bigState, testParams, b.addr, new(big.Int).Mul(big.NewInt(MaxQueue+5), big.NewInt(1000)), b.key, b.pop(testParams), b.enode))
	for i := 0; i < MaxQueue; i++ {
		require.NoError(t, Unbond(bigState, testParams, b.addr, 1, uint64(i)))
	}
	requireIs(t, Unbond(bigState, testParams, b.addr, 1, 1000), ErrQueueFull)
}

// The committee: by seats, then by who bonded first, then by address; at most the maximum; the order is not the order of
// the storage.
func TestCommitteeOrder(t *testing.T) {
	db := newMem()
	actors := make([]actor, 6)
	seats := []int64{2, 5, 2, 1, 5, 3}
	for i := range actors {
		actors[i] = newActor(t, i)
		require.NoError(t, actors[i].bond(t, db, testParams, seats[i]))
	}
	all := Stakers(db)
	require.Len(t, all, 6)
	want := []common.Address{actors[1].addr, actors[4].addr, actors[5].addr, actors[0].addr, actors[2].addr, actors[3].addr}
	for i, m := range all {
		require.Equal(t, want[i], m.Address, "place %d", i)
		require.Equal(t, KeyOf(db, m.Address), m.Key)
	}
	c := Committee(db, testParams) // the maximum is 3
	require.Len(t, c, 3)
	require.Equal(t, want[:3], []common.Address{c[0].Address, c[1].Address, c[2].Address})
	// a staker with no seats is not in it, and comes back with a bond
	require.NoError(t, Unbond(db, testParams, actors[3].addr, 1, 1))
	require.Len(t, Stakers(db), 5)
	require.NoError(t, Bond(db, testParams, actors[3].addr, big.NewInt(1000), nil, nil, ""))
	require.Len(t, Stakers(db), 6)
}

// The coin is conserved: the bonded and the unbonding counters follow every operation, and a random sequence of them never
// breaks the sum (what is bonded and what is queued is what was put in less what was claimed).
func TestCoinIsConserved(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	db := newMem()
	actors := make([]actor, 6)
	for i := range actors {
		actors[i] = newActor(t, i)
		require.NoError(t, actors[i].bond(t, db, testParams, 3))
	}
	in, out := int64(6*3*1000), int64(0)
	height := uint64(1)
	for step := 0; step < 400; step++ {
		a := actors[r.Intn(len(actors))]
		height += uint64(r.Intn(40))
		switch r.Intn(3) {
		case 0:
			n := int64(r.Intn(3) + 1)
			if Bond(db, testParams, a.addr, big.NewInt(n*1000), nil, nil, "") == nil {
				in += n * 1000
			}
		case 1:
			_ = Unbond(db, testParams, a.addr, uint64(r.Intn(3)+1), height)
		case 2:
			if amount, _, err := Claim(db, testParams, a.addr, height); err == nil {
				out += amount.Int64()
			}
		}
		b, u := coins(db)
		require.Equal(t, in-out, b+u, "step %d", step)
		var seats uint64
		for _, x := range actors {
			seats += Seats(db, x.addr)
		}
		require.Equal(t, int64(seats)*1000, b, "step %d: the seats are the coin bonded", step)
	}
}

func TestGenesisInit(t *testing.T) {
	db := newMem()
	regs := make([]Register, 4)
	for i := range regs {
		a := newActor(t, i)
		regs[i] = Register{Address: a.addr, Seats: uint64(i + 1), Key: a.key, POP: a.pop(testParams), Enode: a.enode}
	}
	require.NoError(t, InitGenesis(db, testParams, regs))
	require.Equal(t, uint64(1), db.nonce)
	b, _ := coins(db)
	require.Equal(t, int64(10*1000), b)
	require.Equal(t, uint64(4), ActiveStakers(db))
	// a bad proof in the genesis is an error with the staker named
	bad := newMem()
	regs[2].POP = make([]byte, 96)
	require.Error(t, InitGenesis(bad, testParams, regs))
}

// The slots do not collide: records of different stakers and kinds have their own.
func TestSlotsAreSeparate(t *testing.T) {
	seen := map[common.Hash]string{}
	for kind := byte(1); kind <= 11; kind++ {
		for i := uint64(0); i < 4; i++ {
			for _, a := range []common.Hash{{}, addrHash(common.Address{1}), addrHash(common.Address{2})} {
				s := slot(kind, a, i)
				key := fmt.Sprintf("%d/%x/%d", kind, a, i)
				if old, ok := seen[s]; ok {
					t.Fatalf("%s and %s have the same slot", old, key)
				}
				seen[s] = key
			}
		}
	}
}

// An enode without the acn endpoint has the default port of the consensus network on its host (an IP address): it parses.
func TestEnodeWithoutTheAcnEndpoint(t *testing.T) {
	k := mustKey(t)
	url := "enode://" + fmt.Sprintf("%x", crypto.FromECDSAPub(&k.PublicKey)[1:]) + "@127.0.0.1:30303"
	require.NoError(t, CheckEnode(url))
	require.Error(t, CheckEnode(""))
	require.Error(t, CheckEnode(url+"?acn=example.com:1"))
	require.Error(t, CheckEnode(string(make([]byte, MaxEnodeSize+1))))
}

// On a chain whose consensus messages travel on the engine channel the chain keeps no enode of a staker: a bond with one is
// refused, a bond without one works, the staker has no enode and counts as any other.
func TestBondWithoutEnode(t *testing.T) {
	p := *testParams
	p.NoEnode = true
	db := newMem()
	a := newActor(t, 0)
	requireIs(t, Bond(db, &p, a.addr, big.NewInt(1000), a.key, a.pop(&p), a.enode), ErrEnodeGiven)
	require.Equal(t, uint64(0), Seats(db, a.addr), "a refused bond changes nothing")
	require.NoError(t, Bond(db, &p, a.addr, big.NewInt(2000), a.key, a.pop(&p), ""))
	require.Equal(t, uint64(2), Seats(db, a.addr))
	require.Equal(t, "", EnodeOf(db, a.addr))
	require.Equal(t, a.key, KeyOf(db, a.addr))
	// a chain which has the enodes still needs one
	requireIs(t, Bond(newMem(), testParams, a.addr, big.NewInt(1000), a.key, a.pop(testParams), ""), ErrKeyRequired)
}
