package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// the chain has terms of 100 blocks and the registration of a term closes 20 blocks before it starts
var termParams = &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 10, TermLength: 100, TermFreeze: 20}

// newTermKey makes the keys of a term key and its two proofs for (staker, term).
func newTermKey(t *testing.T, p *Params, staker common.Address, term uint64) (TermKeyInput, common.Address) {
	t.Helper()
	sk, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := crypto.PubkeyToAddress(sk.PublicKey)
	bls := bk.PublicKey().Marshal()
	msg := TermKeyMessage(p.ChainID, term, staker, seal, bls)
	sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
	require.NoError(t, err)
	return TermKeyInput{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}, seal
}

func TestTermOfAndStart(t *testing.T) {
	p := termParams
	for h, want := range map[uint64]uint64{0: 0, 1: 0, 100: 0, 101: 1, 200: 1, 201: 2, 1000: 9, 1001: 10} {
		require.Equal(t, want, p.TermOf(h), "block %d", h)
	}
	require.Equal(t, uint64(1), p.TermStart(0))
	require.Equal(t, uint64(101), p.TermStart(1))
	require.Equal(t, uint64(201), p.TermStart(2))
	// the start of a term is the first block of it
	for term := uint64(0); term < 5; term++ {
		require.Equal(t, term, p.TermOf(p.TermStart(term)))
		if term > 0 {
			require.Equal(t, term-1, p.TermOf(p.TermStart(term)-1))
		}
	}
	require.Zero(t, (&Params{}).TermOf(12345), "no terms")
}

func TestRegisterTermKeys(t *testing.T) {
	db := newMem()
	a := newActor(t, 0)
	require.NoError(t, a.bond(t, db, termParams, 3))

	reg := func(term, height uint64, n int) error {
		var in []TermKeyInput
		for i := 0; i < n; i++ {
			k, _ := newTermKey(t, termParams, a.addr, term)
			in = append(in, k)
		}
		return RegisterTermKeys(db, termParams, a.addr, term, height, in)
	}
	// the right window: the block 50 is in the term 0, the term 1 starts at 101, the registration closes 20 blocks before (80)
	require.NoError(t, reg(1, 50, 2))
	require.Equal(t, uint64(2), TermKeyCount(db, 1))
	require.NoError(t, reg(1, 79, 1), "the third seat")
	requireIs(t, reg(1, 79, 1), ErrTermTooMany)
	keys := TermKeys(db, 1)
	require.Len(t, keys, 3)
	for _, k := range keys {
		require.Equal(t, a.addr, k.Staker)
		require.Equal(t, uint64(1), k.Term)
		owner, ok := PayoutOf(db, k.Seal)
		require.True(t, ok)
		require.Equal(t, a.addr, owner)
	}
	// not the right term, or too late
	requireIs(t, reg(2, 50, 1), ErrTermNotNext)
	requireIs(t, reg(0, 50, 1), ErrTermNotNext)
	requireIs(t, reg(1, 120, 1), ErrTermNotNext)
}

func TestRegisterTermKeysRefusals(t *testing.T) {
	db := newMem()
	a, b := newActor(t, 0), newActor(t, 1)
	require.NoError(t, a.bond(t, db, termParams, 5))
	one := func(staker common.Address, term uint64) TermKeyInput {
		k, _ := newTermKey(t, termParams, staker, term)
		return k
	}
	// the window closes 20 blocks before the term: block 81 is too late for the term 1 (starts at 101)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 81, []TermKeyInput{one(a.addr, 1)}), ErrTermClosed)
	require.NoError(t, RegisterTermKeys(db, termParams, a.addr, 1, 80, []TermKeyInput{one(a.addr, 1)}))
	// a stranger with no seats
	requireIs(t, RegisterTermKeys(db, termParams, b.addr, 1, 10, []TermKeyInput{one(b.addr, 1)}), ErrNotStaker)
	// nothing to register, too many in one call
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, nil), ErrTermEmpty)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, make([]TermKeyInput, MaxTermKeysPerCall+1)), ErrTermCallLimit)
	// a key made for another staker, term, or chain does not hold
	other := one(b.addr, 1)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{other}), ErrBadPOP)
	wrongTerm := one(a.addr, 2)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{wrongTerm}), ErrBadPOP)
	// the seal signature of another key
	good := one(a.addr, 1)
	stranger, err := crypto.GenerateKey()
	require.NoError(t, err)
	msg := TermKeyMessage(termParams.ChainID, 1, a.addr, good.Seal, good.BLS)
	good.SealSig, err = crypto.Sign(crypto.Keccak256(msg), stranger)
	require.NoError(t, err)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{good}), ErrBadSealSig)
	// a key twice in a call, a seal address or a BLS key used before
	k := one(a.addr, 1)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{k, k}), ErrSealUsed)
	require.NoError(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{k}))
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{k}), ErrSealUsed) // the same key again
	// another term: the seal address is used once for ever (checked before the proofs, which are for term 1 anyway)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 2, 150, []TermKeyInput{k}), ErrSealUsed)
	// the bls key of the first bond (the consensus key of the staker) is not a term key
	sk, _ := crypto.GenerateKey()
	reuse := TermKeyInput{Seal: crypto.PubkeyToAddress(sk.PublicKey), BLS: a.key}
	m := TermKeyMessage(termParams.ChainID, 1, a.addr, reuse.Seal, reuse.BLS)
	reuse.POP = a.secret.POPProof(m).Marshal()
	reuse.SealSig, _ = crypto.Sign(crypto.Keccak256(m), sk)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 1, 10, []TermKeyInput{reuse}), ErrKeyUsed)
	// a chain without terms
	requireIs(t, RegisterTermKeys(db, testParams, a.addr, 1, 10, []TermKeyInput{one(a.addr, 1)}), ErrTermLength)
	// a refused call changes nothing
	require.Equal(t, uint64(2), TermKeyCount(db, 1))
}

func TestGenesisTermKeys(t *testing.T) {
	db := newMem()
	a := newActor(t, 0)
	require.NoError(t, a.bond(t, db, termParams, 2))
	k1, s1 := newTermKey(t, termParams, a.addr, 0)
	k2, s2 := newTermKey(t, termParams, a.addr, 0)
	k3, _ := newTermKey(t, termParams, a.addr, 0)
	requireIs(t, InitGenesisTermKeys(db, termParams, a.addr, []TermKeyInput{k1, k2, k3}), ErrTermTooMany)
	require.NoError(t, InitGenesisTermKeys(db, termParams, a.addr, []TermKeyInput{k1, k2}))
	keys := TermKeys(db, 0)
	require.Len(t, keys, 2)
	require.Equal(t, s1, keys[0].Seal)
	require.Equal(t, s2, keys[1].Seal)
	require.Equal(t, k1.BLS, keys[0].BLS)
	// the term 0 is closed to the transaction (it is the term of block 1 and the next term is 1)
	requireIs(t, RegisterTermKeys(db, termParams, a.addr, 0, 1, []TermKeyInput{k3}), ErrTermNotNext)
	// unknown seal address
	_, ok := PayoutOf(db, common.HexToAddress("0x1234"))
	require.False(t, ok)
	// the coin is not touched by the keys
	b, u := coins(db)
	require.Equal(t, int64(2000), b)
	require.Zero(t, u)
}

// Whatever the freeze is, a key is never registered once the seed of the first epoch of its term is made: the registrant would
// choose its key knowing the draw.
func TestRegisterTermKeysClosedBySeed(t *testing.T) {
	p := *termParams
	p.EpochPeriod, p.TermFreeze = 20, 5 // a freeze which alone would leave the registration open until the block 95
	db := newMem()
	a := newActor(t, 0)
	require.NoError(t, a.bond(t, db, &p, 5))
	k, _ := newTermKey(t, &p, a.addr, 1)
	// the term 1 starts at the block 101, in the epoch 5, whose seed is made at the end of the epoch 3 (the block 80)
	require.Equal(t, uint64(5), p.EpochOf(p.TermStart(1)))
	setSeed(db, 5, FallbackSeed(GenesisSeed(p.ChainID), 4))
	requireIs(t, RegisterTermKeys(db, &p, a.addr, 1, 85, []TermKeyInput{k}), ErrTermClosed)
	// the seed is not made yet in another database: the freeze alone decides
	db2 := newMem()
	require.NoError(t, a.bond(t, db2, &p, 5))
	require.NoError(t, RegisterTermKeys(db2, &p, a.addr, 1, 85, []TermKeyInput{k}))
}
