package staking

import (
	"math"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// twoStakers bonds five stakers (three seats for the first) with one term 0 key for the first and returns it with its key.
func lockFixture(t *testing.T) (StateDB, actor, TermKeyInput) {
	db := newMem()
	bondOthers(t, db)
	a := newActor(t, 40)
	require.NoError(t, a.bond(t, db, slashParams, 3))
	in, _ := termKeySecret(t, slashParams, a.addr)
	require.NoError(t, InitGenesisTermKeys(db, slashParams, a.addr, []TermKeyInput{in}))
	return db, a, in
}

// The coin of a staker which has a key is not released before the evidence against the key can not come any more: the end of the last
// term it has a key for, plus the window, whichever is later than the unbonding period.
func TestUnbondIsLockedUntilTheEvidenceWindowOfTheKeysCloses(t *testing.T) {
	db, a, _ := lockFixture(t)
	p := slashParams // term 0 is the blocks 1 to 100, the window 100
	last, ok := LastKeyTerm(db, a.addr)
	require.True(t, ok)
	require.Equal(t, uint64(0), last)
	require.Equal(t, uint64(200), p.EvidenceEnd(0))

	// at block 10: the unbonding period alone would release at 110; the key keeps it until 201
	require.NoError(t, Unbond(db, p, a.addr, 1, 10))
	_, _, err := Claim(db, p, a.addr, 200)
	requireIs(t, err, ErrNothingToClaim)
	paid, taken, err := Claim(db, p, a.addr, 201)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
	require.Equal(t, int64(1000), paid.Int64())

	// after the window an unbond is released after the unbonding period only
	require.NoError(t, Unbond(db, p, a.addr, 1, 500))
	_, _, err = Claim(db, p, a.addr, 599)
	requireIs(t, err, ErrNothingToClaim)
	_, taken, err = Claim(db, p, a.addr, 600)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
}

func TestUnbondOfAStakerWithoutKeysIsNotLocked(t *testing.T) {
	db := newMem()
	bondOthers(t, db)
	a := newActor(t, 41)
	require.NoError(t, a.bond(t, db, slashParams, 2))
	_, ok := LastKeyTerm(db, a.addr)
	require.False(t, ok)
	require.NoError(t, Unbond(db, slashParams, a.addr, 1, 10))
	_, taken, err := Claim(db, slashParams, a.addr, 10+slashParams.UnbondingPeriod)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
}

// A key registered for the term to come locks the stake until the end of that term (and its window).
func TestAKeyForTheNextTermExtendsTheLock(t *testing.T) {
	db, a, _ := lockFixture(t)
	p := slashParams
	next, _ := termKeySecretFor(t, p, a.addr, 1)
	require.NoError(t, RegisterTermKeys(db, p, a.addr, 1, 50, []TermKeyInput{next}))
	last, _ := LastKeyTerm(db, a.addr)
	require.Equal(t, uint64(1), last)
	require.NoError(t, Unbond(db, p, a.addr, 1, 60))
	_, _, err := Claim(db, p, a.addr, p.EvidenceEnd(1))
	requireIs(t, err, ErrNothingToClaim)
	_, taken, err := Claim(db, p, a.addr, p.EvidenceEnd(1)+1)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
}

// A penalty which comes in the last block of the window is still taken from the stake: it is in the queue.
func TestTheLockKeepsTheStakeForALateEvidence(t *testing.T) {
	db, a, in := lockFixture(t)
	_ = in
	p := slashParams
	require.NoError(t, Unbond(db, p, a.addr, 3, 5)) // everything out, a committee floor is fine: others are four
	require.Equal(t, int64(3000), Stake(db, p, a.addr).Int64(), "the queue counts as stake")
	_, _, err := Claim(db, p, a.addr, p.EvidenceEnd(0))
	requireIs(t, err, ErrNothingToClaim)
}

// PruneKeys deletes the records of the keys of a term once its window is closed, PruneChunk in a block, and never before.
func TestPruneKeysDeletesAfterTheWindowInChunks(t *testing.T) {
	db := newMem()
	p := *slashParams
	p.MaxCommitteeSize = 10
	bondOthers(t, db)
	a := newActor(t, 50)
	require.NoError(t, a.bond(t, db, &p, MaxTermKeysPerCall))
	var ins []TermKeyInput
	for i := 0; i < 3; i++ {
		in, _ := termKeySecret(t, &p, a.addr)
		ins = append(ins, in)
	}
	require.NoError(t, InitGenesisTermKeys(db, &p, a.addr, ins))
	for _, in := range ins {
		_, ok := SealOwner(db, in.Seal)
		require.True(t, ok)
	}

	// the window of term 0 is open to block 200: nothing is deleted
	for _, h := range []uint64{1, 100, 200} {
		PruneKeys(db, &p, h)
		require.Equal(t, uint64(0), KeysPruned(db), "block %d", h)
		_, ok := SealOwner(db, ins[0].Seal)
		require.True(t, ok)
	}
	// at 201 the keys of term 0 are deleted (3 of them fit one chunk) and the cursor is on term 1
	PruneKeys(db, &p, 201)
	require.Equal(t, uint64(1), KeysPruned(db))
	for _, in := range ins {
		_, ok := SealOwner(db, in.Seal)
		require.False(t, ok, "a deleted key is not found")
		require.Equal(t, hashOfU64(2), db.GetState(Address, slot(kSealUsed, addrHash(in.Seal), 0)), "the seal address stays used")
		require.Equal(t, common.Hash{}, db.GetState(Address, slot(kSealInfo, addrHash(in.Seal), 0)))
	}
	require.Empty(t, TermKeys(db, 0))
	// a deleted key can not be registered again, by its seal address or its BLS key
	requireIs(t, checkTermKey(db, &p, a.addr, 1, ins[0]), ErrSealUsed)
	// term 1 has no keys: its window (to block 300) closes at 301, and then the cursor goes on
	PruneKeys(db, &p, 250)
	require.Equal(t, uint64(1), KeysPruned(db))
	PruneKeys(db, &p, 301)
	require.Equal(t, uint64(2), KeysPruned(db))
	// running it again for the same block changes nothing which matters
	before := len(db.storage)
	PruneKeys(db, &p, 301)
	require.Equal(t, uint64(2), KeysPruned(db), "the window of term 2 is open to block 400")
	require.Equal(t, before, len(db.storage), "nothing is written when nothing is pruned")
	PruneKeys(db, &p, 401)
	require.Equal(t, uint64(3), KeysPruned(db))
}

func TestPruneKeysChunkBound(t *testing.T) {
	db := newMem()
	p := *slashParams
	for i := uint64(0); i < PruneChunk*2+5; i++ {
		var seal common.Hash
		seal[31], seal[30] = byte(i), byte(i>>8)
		seal[0] = 0x77
		s := common.BytesToAddress(seal.Bytes())
		db.SetState(Address, slot(kSealUsed, addrHash(s), 0), hashOfU64(1))
		db.SetState(Address, slot(kTermList, hashOfU64(0), i), addrHash(s))
		db.SetState(Address, slot(kTermCount, common.Hash{}, 0), hashOfU64(i+1))
	}
	PruneKeys(db, &p, 201)
	require.Equal(t, uint64(0), KeysPruned(db), "one chunk of two and a bit: the term is not done")
	require.Equal(t, uint64(PruneChunk), u64(db.GetState(Address, slot(kPrune, common.Hash{}, 1))))
	PruneKeys(db, &p, 202)
	PruneKeys(db, &p, 203)
	require.Equal(t, uint64(1), KeysPruned(db))
	_ = big.NewInt
}

// termKeySecretFor is a key registration for the term (the signed message names the term).
func termKeySecretFor(t *testing.T, p *Params, staker common.Address, term uint64) (TermKeyInput, interface{}) {
	sk, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := crypto.PubkeyToAddress(sk.PublicKey)
	bls := bk.PublicKey().Marshal()
	msg := TermKeyMessage(p.ChainID, term, staker, seal, bls)
	sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
	require.NoError(t, err)
	return TermKeyInput{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}, bk
}

// A second call for the same block (or an older one) on the same state deletes nothing more: the state root of a node does not depend on
// how many times it asked.
func TestPruneKeysOncePerBlock(t *testing.T) {
	db := newMem()
	p := *slashParams
	for i := uint64(0); i < PruneChunk*2; i++ {
		var seal common.Hash
		seal[31], seal[30], seal[0] = byte(i), byte(i>>8), 0x66
		s := common.BytesToAddress(seal.Bytes())
		db.SetState(Address, slot(kSealUsed, addrHash(s), 0), hashOfU64(1))
		db.SetState(Address, slot(kTermList, hashOfU64(0), i), addrHash(s))
		db.SetState(Address, slot(kTermCount, common.Hash{}, 0), hashOfU64(i+1))
	}
	PruneKeys(db, &p, 201)
	PruneKeys(db, &p, 201)
	PruneKeys(db, &p, 200)
	require.Equal(t, uint64(PruneChunk), u64(db.GetState(Address, slot(kPrune, common.Hash{}, 1))), "one chunk for the block, however often it is asked")
	PruneKeys(db, &p, 202)
	require.Equal(t, uint64(1), KeysPruned(db))
}

// An unbonding period which wraps makes a window with no end: nothing is released or deleted for good, never at once.
func TestUnbondingPeriodWhichWrapsIsAWindowWithNoEnd(t *testing.T) {
	p := *slashParams
	p.UnbondingPeriod = math.MaxUint64
	require.Equal(t, uint64(math.MaxUint64), p.EvidenceEnd(0))
	db := newMem()
	PruneKeys(db, &p, 100000)
	require.Equal(t, uint64(0), KeysPruned(db))

	// an unbond of a staker with a key is never released, also when the period is just under the wrap (the +1 of the end must not wrap)
	wrap := *slashParams
	wrap.UnbondingPeriod = math.MaxUint64 - 5
	require.Equal(t, uint64(math.MaxUint64), wrap.EvidenceEnd(0))
	wdb, a, _ := lockFixture(t)
	require.NoError(t, Unbond(wdb, &wrap, a.addr, 1, 2))
	_, _, err := Claim(wdb, &wrap, a.addr, math.MaxUint64-3)
	requireIs(t, err, ErrNothingToClaim)
}
