package legacypool

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"sync/atomic"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// A verifier which accepts every proof unless told otherwise (the pool tests have no keys of a ceremony), and counts its calls.
type anonFake struct {
	fail  atomic.Pointer[anonFail]
	calls atomic.Int64
}

func (f *anonFake) take() error {
	f.calls.Add(1)
	if e := f.fail.Load(); e != nil {
		return e
	}
	return nil
}
func (f *anonFake) VerifyRegister(*stageb.Proof, *stageb.RegisterInputs) error { return f.take() }
func (f *anonFake) VerifyDeposit(*stageb.Proof, *stageb.DepositInputs) error   { return f.take() }
func (f *anonFake) VerifyExit(*stageb.Proof, *stageb.ExitInputs) error         { return f.take() }
func (f *anonFake) VerifyBond(*stageb.Proof, *stageb.BondInputs) error         { return f.take() }
func (f *anonFake) VerifyUnshield(*stageb.Proof, *stageb.UnshieldInputs) error { return f.take() }

type anonFixture struct {
	t      *testing.T
	pool   *LegacyPool
	db     *state.StateDB
	fake   *anonFake
	config *params.ChainConfig
	root   common.Hash
}

type anonFail struct{ msg string }

func (e *anonFail) Error() string { return e.msg }

func fe(v uint64) []byte { var e fr.Element; e.SetUint64(v); b := e.Bytes(); return b[:] }

func anonSetup(t *testing.T, mutate func(*params.ZBFTStageB)) *anonFixture {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5}
	for i := 0; i < 7; i++ {
		z.StageB.Notes = append(z.StageB.Notes, params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()})
	}
	if mutate != nil {
		mutate(z.StageB)
	}
	cfg := *params.TestChainConfig
	cfg.ZBFT = z
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	p := staking.ParamsOf(cfg.ChainID, z)
	coin, err := ledger.InitGenesis(db, p)
	require.NoError(t, err)
	db.AddBalance(staking.Address, uint256.MustFromBig(coin), big.NewInt(0), tracing.BalanceChangeUnspecified)
	l, err := ledger.New(db, p, nil)
	require.NoError(t, err)
	l.SealRoots()
	root := l.Root()
	fake := &anonFake{}
	t.Cleanup(vm.SetStageBVerifier(func(*params.ZBFTStageB) (ledger.Verifier, error) { return fake, nil }))
	chain := &anonChain{testBlockChain: newTestBlockChain(10_000_000, db, new(event.Feed)), cfg: &cfg}
	pool := NewTxPool(testTxPoolConfig, &cfg, chain)
	<-pool.initDoneCh
	t.Cleanup(func() { pool.Stop() })
	return &anonFixture{t, pool, db, fake, &cfg, root}
}

type anonChain struct {
	*testBlockChain
	cfg *params.ChainConfig
}

func (c *anonChain) Config() *params.ChainConfig { return c.cfg }

// unshield is the calldata of an unshield of 1 wei of the note `nf`.
func (f *anonFixture) unshield(nf uint64) []byte {
	to := common.HexToAddress("0xcafe")
	in := append([]byte{vm.StageBOpUnshield}, fe(nf)...)
	in = append(in, fe(nf+5000)...)
	in = append(in, f.root[:]...)
	in = append(in, common.BigToHash(big.NewInt(1)).Bytes()...)
	in = append(in, to[:]...)
	return append(in, make([]byte, 256)...)
}

func (f *anonFixture) tx(key *ecdsa.PrivateKey, nonce uint64, data []byte, value int64, gas uint64, price int64) *types.Transaction {
	to := params.ZBFTStakingAddress
	tx, err := types.SignTx(types.NewTransaction(nonce, to, big.NewInt(value), gas, big.NewInt(price), data), types.NewEIP155Signer(f.config.ChainID), key)
	require.NoError(f.t, err)
	return tx
}

func (f *anonFixture) funded() *ecdsa.PrivateKey {
	key, _ := crypto.GenerateKey()
	testAddBalance(f.pool, crypto.PubkeyToAddress(key.PublicKey), big.NewInt(1e18))
	return key
}

func (f *anonFixture) add(tx *types.Transaction) error {
	return f.pool.addRemoteSync(tx)
}

// The pool keeps an anonymous operation which is valid now, and the check leaves its state as it was.
func TestPoolAcceptsAValidAnonymousOperation(t *testing.T) {
	f := anonSetup(t, nil)
	key := f.funded()
	before := f.pool.currentState.IntermediateRoot(true)
	tx := f.tx(key, 0, f.unshield(1), 0, 3_000_000, 10)
	require.NoError(t, f.add(tx))
	require.Equal(t, before, f.pool.currentState.IntermediateRoot(true), "the check takes its writes back")
	pending, queued := f.pool.Stats()
	require.Equal(t, 1, pending)
	require.Zero(t, queued)
	require.Equal(t, 1, f.pool.all.anonCount())
	require.NoError(t, validateTxPoolInternals(f.pool))
	// an ordinary transaction of the chain is not touched by the rule
	other := f.funded()
	ordinary, _ := types.SignTx(types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, big.NewInt(10), nil), types.NewEIP155Signer(f.config.ChainID), other)
	require.NoError(t, f.add(ordinary))
	require.Equal(t, 1, f.pool.all.anonCount())
	// a deposit and a report are ordinary calls: they can fail in a block, the pool does not run them
	dep := f.tx(f.funded(), 0, append([]byte{vm.StageBOpDeposit}, make([]byte, 5)...), 0, 3_000_000, 10)
	require.NoError(t, f.add(dep))
	require.Equal(t, 1, f.pool.all.anonCount())
}

// What is wrong whatever the state is is ErrAnonMalformed (the peer is dropped); what depends on the state is not.
func TestPoolRefusesAnonymousOperations(t *testing.T) {
	f := anonSetup(t, nil)
	key := f.funded()
	good := f.unshield(2)

	malformed := map[string]*types.Transaction{
		"coin":      f.tx(key, 0, good, 1, 3_000_000, 10),
		"gas":       f.tx(key, 0, good, 0, 100_000, 10),
		"truncated": f.tx(key, 0, good[:len(good)-3], 0, 3_000_000, 10),
	}
	for name, tx := range malformed {
		err := f.add(tx)
		require.Error(t, err, name)
		require.True(t, errors.Is(err, txpool.ErrAnonMalformed), "%s: %v", name, err)
	}
	// again: the answer comes from the memory of the pool, without work
	err := f.add(malformed["coin"])
	require.True(t, errors.Is(err, txpool.ErrAnonMalformed), "%v", err)
	require.Zero(t, f.pool.all.Count())

	// a proof which does not verify
	f.fake.fail.Store(&anonFail{"no"})
	bad := f.tx(key, 0, f.unshield(3), 0, 3_000_000, 10)
	err = f.add(bad)
	require.Error(t, err)
	require.False(t, errors.Is(err, txpool.ErrAnonMalformed), "a proof the state refuses is nobody's fault: %v", err)
	require.True(t, errors.Is(err, txpool.ErrAnonProof), "a proof which was checked and failed says so (the peer is scored): %v", err)
	calls := f.fake.calls.Load()
	err = f.add(bad)
	require.True(t, errors.Is(err, txpool.ErrAnonProof), "the answer kept for the hash says so too: %v", err)
	require.Equal(t, calls, f.fake.calls.Load(), "a junk transaction which comes again is not verified again")
	f.fake.fail.Store(nil)

	// a nonce gap: an operation must be executable now
	err = f.add(f.tx(key, 5, f.unshield(4), 0, 3_000_000, 10))
	require.True(t, errors.Is(err, txpool.ErrAnonGapped), "%v", err)
	require.Zero(t, f.pool.all.Count())
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// One transaction for each nullifier: another which pays less than the price bump is refused, one which pays it takes the place.
func TestPoolKeepsOneAnonymousOperationForANullifier(t *testing.T) {
	f := anonSetup(t, nil)
	a, b := f.funded(), f.funded()
	first := f.tx(a, 0, f.unshield(7), 0, 3_000_000, 100)
	require.NoError(t, f.add(first))
	err := f.add(f.tx(b, 0, f.unshield(7), 0, 3_000_000, 105))
	require.True(t, errors.Is(err, txpool.ErrAnonUnderpriced), "%v", err)
	require.False(t, errors.Is(err, txpool.ErrAnonProof), "a refusal of the state is no failed proof: %v", err)
	require.NotNil(t, f.pool.Get(first.Hash()))
	better := f.tx(b, 0, f.unshield(7), 0, 3_000_000, 110)
	require.NoError(t, f.add(better))
	require.Nil(t, f.pool.Get(first.Hash()), "the first one left")
	require.NotNil(t, f.pool.Get(better.Hash()))
	require.Equal(t, 1, f.pool.all.anonCount())
	require.Equal(t, better.Hash(), f.pool.all.anonHolder(mustNullifier(t, better)).Hash())
	require.NoError(t, validateTxPoolInternals(f.pool))
	// the same sender and nonce with a better price: the pool's own replacement
	again := f.tx(b, 0, f.unshield(7), 0, 3_000_000, 130)
	require.NoError(t, f.add(again))
	require.Equal(t, 1, f.pool.all.anonCount())
	require.Nil(t, f.pool.Get(better.Hash()))
	require.NoError(t, validateTxPoolInternals(f.pool))
}

func mustNullifier(t *testing.T, tx *types.Transaction) common.Hash {
	nf, ok := anonNullifierOf(tx, nil)
	require.True(t, ok)
	return nf
}

// The pool keeps four blocks of each lane and no more; a full lane takes a transaction which pays more in the place of the cheapest, and
// only that; the other lane is not touched.
func TestPoolBoundsAnonymousOperations(t *testing.T) {
	f := anonSetup(t, func(b *params.ZBFTStageB) { b.AnonRegisters, b.AnonOther = 1, 2 })
	require.Equal(t, 4, f.pool.anonLaneCap(staking.LaneRegister))
	require.Equal(t, 8, f.pool.anonLaneCap(staking.LaneOther))
	txs := make([]*types.Transaction, 8)
	for i := range txs {
		txs[i] = f.tx(f.funded(), 0, f.unshield(uint64(20+i)), 0, 3_000_000, int64(100+i))
		require.NoError(t, f.add(txs[i]), i)
	}
	// full: one which pays no more than the cheapest (100) is refused
	err := f.add(f.tx(f.funded(), 0, f.unshield(99), 0, 3_000_000, 100))
	require.True(t, errors.Is(err, txpool.ErrAnonPoolFull), "%v", err)
	// one which pays more takes the place of the cheapest
	better := f.tx(f.funded(), 0, f.unshield(98), 0, 3_000_000, 500)
	require.NoError(t, f.add(better))
	require.Nil(t, f.pool.Get(txs[0].Hash()), "the cheapest left")
	require.NotNil(t, f.pool.Get(better.Hash()))
	require.Equal(t, 8, f.pool.all.anonCount())
	// a replacement of a pooled nullifier is not a new place
	require.NoError(t, f.add(f.tx(f.funded(), 0, f.unshield(21), 0, 3_000_000, 200)))
	require.Equal(t, 8, f.pool.all.anonCount())
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// A transaction of a nonce which is queued behind one which is not promoted yet is not a gap: the pool takes the transactions of a sender
// in a batch, and in the order a wallet sends them.
func TestPoolAcceptsAnonymousOperationsInOrderOfNonce(t *testing.T) {
	f := anonSetup(t, nil)
	key := f.funded()
	t0, t1, t2 := f.tx(key, 0, f.unshield(41), 0, 3_000_000, 10), f.tx(key, 1, f.unshield(42), 0, 3_000_000, 10), f.tx(key, 2, f.unshield(43), 0, 3_000_000, 10)
	for i, err := range f.pool.Add([]*types.Transaction{t0, t1, t2}, false, true) {
		require.NoError(t, err, i)
	}
	require.Equal(t, 3, f.pool.all.anonCount())
	// one after the other, with no wait for the promotion
	key2 := f.funded()
	a0, a1 := f.tx(key2, 0, f.unshield(44), 0, 3_000_000, 10), f.tx(key2, 1, f.unshield(45), 0, 3_000_000, 10)
	require.NoError(t, f.pool.addRemoteSync(a0))
	require.NoError(t, f.pool.addRemoteSync(a1))
	// a real gap is still refused
	err := f.add(f.tx(f.funded(), 3, f.unshield(46), 0, 3_000_000, 10))
	require.True(t, errors.Is(err, txpool.ErrAnonGapped), "%v", err)
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// A transaction which replaces another for its nullifier removes the old one only when it is in: a refusal after the check leaves the old
// one where it was; the same sender cannot move a nullifier to another nonce.
func TestPoolSupersedesOnlyWhenTheNewOneIsIn(t *testing.T) {
	f := anonSetup(t, nil)
	a, b := f.funded(), f.funded()
	old := f.tx(a, 0, f.unshield(51), 0, 3_000_000, 100)
	require.NoError(t, f.add(old))
	// the same sender at another nonce: refused, the old one stays
	moved := f.tx(a, 1, f.unshield(51), 0, 3_000_000, 200)
	err := f.add(moved)
	require.True(t, errors.Is(err, txpool.ErrAnonUnderpriced), "%v", err)
	require.NotNil(t, f.pool.Get(old.Hash()))
	// another sender with a sender with no funds for the gas: refused before anything is removed
	poor, _ := crypto.GenerateKey()
	require.Error(t, f.add(f.tx(poor, 0, f.unshield(51), 0, 3_000_000, 500)))
	require.NotNil(t, f.pool.Get(old.Hash()))
	require.Equal(t, 1, f.pool.all.anonCount())
	// a refusal after the plan (the sender's own pending transaction at that nonce asks for a higher bump) leaves the old holder in place
	c, d := f.funded(), f.funded()
	own := f.tx(c, 0, f.unshield(52), 0, 3_000_000, 1000)
	require.NoError(t, f.add(own))
	holder := f.tx(d, 0, f.unshield(53), 0, 3_000_000, 500)
	require.NoError(t, f.add(holder))
	err = f.add(f.tx(c, 0, f.unshield(53), 0, 3_000_000, 600)) // over the holder's bump (550), under its own (1100)
	require.True(t, errors.Is(err, txpool.ErrReplaceUnderpriced), "%v", err)
	require.NotNil(t, f.pool.Get(holder.Hash()), "the holder stays when the new one is not in")
	require.NotNil(t, f.pool.Get(own.Hash()))
	// one which pays the bump and is in: the old one is out
	require.NoError(t, f.add(f.tx(b, 0, f.unshield(51), 0, 3_000_000, 120)))
	require.Nil(t, f.pool.Get(old.Hash()))
	require.Equal(t, 3, f.pool.all.anonCount())
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// A transaction nobody can pay for costs no proof check; a proof which failed on the head is checked again on the next head.
func TestPoolChecksFundsBeforeTheProofAndForgetsStateFailures(t *testing.T) {
	f := anonSetup(t, nil)
	poor, _ := crypto.GenerateKey()
	before := f.fake.calls.Load()
	require.Error(t, f.add(f.tx(poor, 0, f.unshield(71), 0, 3_000_000, 10)))
	require.Equal(t, before, f.fake.calls.Load(), "no proof was verified for a sender with no funds")

	key := f.funded()
	tx := f.tx(key, 0, f.unshield(72), 0, 3_000_000, 10)
	f.fake.fail.Store(&anonFail{"no"})
	require.Error(t, f.add(tx))
	calls := f.fake.calls.Load()
	require.Error(t, f.add(tx))
	require.Equal(t, calls, f.fake.calls.Load(), "the same head: remembered")
	// the head moves (another state root), and the proof is looked at again
	h := f.pool.chain.CurrentBlock()
	require.Error(t, f.pool.anonBad.get(tx.Hash(), h.Root))
	require.NoError(t, f.pool.anonBad.get(tx.Hash(), common.Hash{1}), "a failure of the head is not one of another")
	f.fake.fail.Store(nil)
	// a failure of the shape holds on every head
	bad := f.tx(key, 0, f.unshield(73)[:30], 0, 3_000_000, 10)
	require.Error(t, f.add(bad))
	require.Error(t, f.pool.anonBad.get(bad.Hash(), common.Hash{1}))
}

// A new head makes the pool check what it holds again: a nullifier which a block spent, a proof which does not hold any more.
func TestPoolSweepsAnonymousOperations(t *testing.T) {
	f := anonSetup(t, nil)
	k1, k2 := f.funded(), f.funded()
	t1, t2 := f.tx(k1, 0, f.unshield(31), 0, 3_000_000, 10), f.tx(k2, 0, f.unshield(32), 0, 3_000_000, 10)
	require.NoError(t, f.add(t1))
	require.NoError(t, f.add(t2))
	f.pool.mu.Lock()
	f.pool.sweepAnon()
	f.pool.mu.Unlock()
	require.Equal(t, 2, f.pool.all.anonCount(), "valid ones stay")
	// a block spends the nullifier 31
	p := staking.ParamsOf(f.config.ChainID, f.config.ZBFT)
	f.pool.mu.Lock()
	l, err := ledger.New(f.pool.currentState, p, &anonFake{})
	require.NoError(t, err)
	body := f.unshield(31)[1:]
	args, err := ledger.DecodeUnshield(body)
	require.NoError(t, err)
	_, err = l.Unshield(args, common.Address{})
	f.pool.mu.Unlock()
	require.NoError(t, err)
	<-f.pool.requestReset(nil, nil) // a new head: the pool resets, and checks what it holds again
	require.Nil(t, f.pool.Get(t1.Hash()), "its nullifier is spent")
	require.NotNil(t, f.pool.Get(t2.Hash()))
	require.Equal(t, 1, f.pool.all.anonCount())
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// A chain which is not stage B has no such rule: the same transaction is an ordinary one.
func TestPoolNoRuleOnAnotherChain(t *testing.T) {
	pool, key := setupTxPool()
	defer pool.Stop()
	testAddBalance(pool, crypto.PubkeyToAddress(key.PublicKey), big.NewInt(1e18))
	to := params.ZBFTStakingAddress
	tx, _ := types.SignTx(types.NewTransaction(0, to, big.NewInt(1), 3_000_000, big.NewInt(10), []byte{vm.StageBOpUnshield, 1, 2}), types.NewEIP155Signer(params.TestChainConfig.ChainID), key)
	require.NoError(t, pool.addRemoteSync(tx))
	require.Zero(t, pool.all.anonCount())
}

// The index of the nullifiers: removing a transaction does not take the nullifier of another which holds it now.
func TestLookupAnonymousIndex(t *testing.T) {
	f := anonSetup(t, nil)
	a, b := f.funded(), f.funded()
	t1, t2 := f.tx(a, 0, f.unshield(61), 0, 3_000_000, 10), f.tx(b, 0, f.unshield(61), 0, 3_000_000, 20)
	nf := mustNullifier(t, t1)
	require.Equal(t, nf, mustNullifier(t, t2))
	l := newLookup(nil)
	l.Add(t1, false)
	require.Equal(t, t1.Hash(), l.anonHolder(nf).Hash())
	l.Add(t2, false) // (the pool does not do this: it removes the first before it adds the second)
	require.Equal(t, t2.Hash(), l.anonHolder(nf).Hash())
	l.Remove(t1.Hash())
	require.NotNil(t, l.anonHolder(nf), "the second still holds the nullifier")
	require.Equal(t, 1, l.anonCount())
	l.Remove(t2.Hash())
	require.Nil(t, l.anonHolder(nf))
	require.Zero(t, l.anonCount())
	require.Empty(t, l.anonHashes())
}

// A full lane makes room by the cheapest transaction of another sender only: removing one of the sender's own would leave its later
// transactions behind a gap.
func TestPoolDoesNotEvictTheSendersOwn(t *testing.T) {
	f := anonSetup(t, func(b *params.ZBFTStageB) { b.AnonRegisters, b.AnonOther = 1, 2 })
	key := f.funded()
	for i := uint64(0); i < 8; i++ {
		require.NoError(t, f.add(f.tx(key, i, f.unshield(80+i), 0, 3_000_000, 10)), i)
	}
	err := f.add(f.tx(key, 8, f.unshield(90), 0, 3_000_000, 1000))
	require.True(t, errors.Is(err, txpool.ErrAnonPoolFull), "%v", err)
	require.Equal(t, 8, f.pool.all.anonCount())
	require.NoError(t, validateTxPoolInternals(f.pool))
}

// One funded sender, one junk proof under many nonces: each is a new hash, so each is checked (the cost the rate and the score of the peers
// bound, eth/fetcher), and each says ErrAnonProof so that the peer which relays them is scored. A transaction with a bad shape says no such
// thing.
func TestPoolSaysErrAnonProofForEveryCheckedFailure(t *testing.T) {
	f := anonSetup(t, nil)
	key := f.funded()
	f.fake.fail.Store(&anonFail{"no"})
	calls := f.fake.calls.Load()
	for n := uint64(0); n < 5; n++ {
		err := f.add(f.tx(key, n, f.unshield(90), 0, 3_000_000, 10))
		require.True(t, errors.Is(err, txpool.ErrAnonProof), "nonce %d: %v", n, err)
	}
	require.EqualValues(t, calls+5, f.fake.calls.Load(), "five hashes, five checks: the junk costs a check each")
	f.fake.fail.Store(nil)
	// a shape which is wrong is refused before any check, and is no failed proof
	calls = f.fake.calls.Load()
	err := f.add(f.tx(key, 0, f.unshield(91)[:20], 0, 3_000_000, 10))
	require.True(t, errors.Is(err, txpool.ErrAnonMalformed), "%v", err)
	require.False(t, errors.Is(err, txpool.ErrAnonProof), "%v", err)
	require.Equal(t, calls, f.fake.calls.Load())
}

// What the pool can refuse before the proof it refuses before it: no pairing is paid for a root the tree does not know, a nullifier a pooled
// transaction holds which this one does not outbid, or a lane which is full. What it can only refuse after (a nonce gap, here) is a strike,
// ErrAnonWasted: the sender paid nothing and the node paid a proof.
func TestPoolRefusesBeforeThePairingWhatItCan(t *testing.T) {
	f := anonSetup(t, nil)
	a, b := f.funded(), f.funded()

	// an unknown root
	data := f.unshield(120)
	copy(data[1+32+32:1+32+32+32], common.Hash{7}.Bytes())
	calls := f.fake.calls.Load()
	err := f.add(f.tx(a, 0, data, 0, 3_000_000, 10))
	require.True(t, errors.Is(err, ledger.ErrRoot), "%v", err)
	require.False(t, errors.Is(err, txpool.ErrAnonProof) || errors.Is(err, txpool.ErrAnonWasted), "no proof was paid for: %v", err)
	require.Equal(t, calls, f.fake.calls.Load(), "no pairing for an unknown root")

	// a nullifier a pooled transaction holds, not outbid
	require.NoError(t, f.add(f.tx(a, 0, f.unshield(121), 0, 3_000_000, 100)))
	calls = f.fake.calls.Load()
	err = f.add(f.tx(b, 0, f.unshield(121), 0, 3_000_000, 101))
	require.True(t, errors.Is(err, txpool.ErrAnonUnderpriced), "%v", err)
	require.False(t, errors.Is(err, txpool.ErrAnonWasted), "%v", err)
	require.Equal(t, calls, f.fake.calls.Load(), "no pairing for a transaction which cannot take the place")

	// a nonce gap is found under the lock, after the proof: the proof was paid for and the refusal is a strike
	err = f.add(f.tx(b, 5, f.unshield(122), 0, 3_000_000, 10))
	require.True(t, errors.Is(err, txpool.ErrAnonGapped), "%v", err)
	require.True(t, errors.Is(err, txpool.ErrAnonWasted), "%v", err)
	require.Equal(t, calls+1, f.fake.calls.Load(), "the proof was checked once")
}

// A transaction with the V of 37 is a private one on every chain but chain ID 1, which has none (#297): there it is a public
// call, and an anonymous operation holds its nullifier.
func TestAnAnonymousOperationOfChainOneHoldsItsNullifier(t *testing.T) {
	f := anonSetup(t, nil)
	data := f.unshield(77)
	acct := params.ZBFTStakingAddress
	key := f.funded()
	op, err := types.SignTx(types.NewTransaction(0, acct, new(big.Int), 3_000_000, big.NewInt(10), data), types.NewEIP155Signer(big.NewInt(1)), key)
	require.NoError(t, err)
	v, _, _ := op.RawSignatureValues()
	for nonce := uint64(1); v.Uint64() != 37 && nonce < 40; nonce++ { // the V of the chain 1: 37 or 38; take a 37
		op, err = types.SignTx(types.NewTransaction(nonce, acct, new(big.Int), 3_000_000, big.NewInt(10), data), types.NewEIP155Signer(big.NewInt(1)), key)
		require.NoError(t, err)
		v, _, _ = op.RawSignatureValues()
	}
	require.EqualValues(t, 37, v.Uint64())
	nf, ok := anonNullifierOf(op, big.NewInt(1))
	require.True(t, ok, "a public call of the account on chain 1")
	_, ok = anonNullifierOf(op, big.NewInt(10))
	require.False(t, ok, "on another chain the V is a private transaction")
	require.NotEqual(t, common.Hash{}, nf)
	// the lookup of the pool of a chain holds it by that nullifier, and lets it go
	l := newLookup(big.NewInt(1))
	l.Add(op, false)
	require.Equal(t, op.Hash(), l.anonHolder(nf).Hash())
	l.Remove(op.Hash())
	require.Nil(t, l.anonHolder(nf))
	other := newLookup(big.NewInt(10))
	other.Add(op, false)
	require.Nil(t, other.anonHolder(nf), "a private transaction holds no nullifier")
}
