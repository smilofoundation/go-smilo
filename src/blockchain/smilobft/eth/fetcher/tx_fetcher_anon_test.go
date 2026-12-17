package fetcher

import (
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The rate and the score of the peers for the anonymous operations of a stage B chain (core/txpool/anonlimit.go, SetAnonLimit).

type anonClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *anonClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *anonClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// anonTxs makes n transactions with nonces from..from+n-1; the ones whose nonce is below anonBelow are the "anonymous" ones of the test.
func anonTxs(from, n int) []*types.Transaction {
	txs := make([]*types.Transaction, n)
	for i := range txs {
		txs[i] = types.NewTx(&types.LegacyTx{Nonce: uint64(from + i), Gas: 21000, GasPrice: big.NewInt(1), To: &common.Address{1}})
	}
	return txs
}

type anonRig struct {
	f        *TxFetcher
	clock    *anonClock
	dropped  chan string
	passed   atomic.Int64
	accepted chan []common.Hash
	answer   func(*types.Transaction) error
}

// newAnonRig makes a fetcher whose pool answers with rig.answer for each transaction; the transactions with a nonce below anonBelow are
// anonymous.
func newAnonRig(t *testing.T, policy txpool.AnonPolicy, anonBelow uint64) *anonRig {
	r := &anonRig{clock: &anonClock{t: time.Unix(5000, 0)}, dropped: make(chan string, 64), accepted: make(chan []common.Hash, 64)}
	r.answer = func(*types.Transaction) error { return nil }
	r.f = NewTxFetcher(nil,
		func(common.Hash, byte) error { return nil },
		func(txs []*types.Transaction) []error {
			require.NotEmpty(t, txs, "the pool is not called with nothing")
			r.passed.Add(int64(len(txs)))
			errs := make([]error, len(txs))
			for i, tx := range txs {
				errs[i] = r.answer(tx)
			}
			return errs
		},
		func(string, []common.Hash) error { return nil },
		func(peer string) {
			select {
			case r.dropped <- peer:
			default:
			}
		},
		func(peer string, hashes []common.Hash) {
			select {
			case r.accepted <- hashes:
			default:
			}
		})
	r.f.SetAnonLimit(func(tx *types.Transaction) bool { return tx.Nonce() < anonBelow }, txpool.NewAnonLimiter(policy, r.clock.now), func(peer string) bool { return peer == "exempt" })
	r.f.Start()
	t.Cleanup(r.f.Stop)
	return r
}

func policyOf(burst, perSecond, strikes float64) txpool.AnonPolicy {
	return txpool.AnonPolicy{Burst: burst, PerSecond: perSecond, StrikeLimit: strikes, StrikeLeak: 1, Keep: time.Minute, MaxPeers: 16}
}

func (r *anonRig) noDrop(t *testing.T) {
	t.Helper()
	select {
	case p := <-r.dropped:
		t.Fatalf("peer %s was dropped", p)
	case <-time.After(150 * time.Millisecond):
	}
}

// A peer past its bucket: the rest is not given to the pool, no peer is dropped, and the answers keep the place of their transactions
// (the accepted ones are the ones the pool accepted, whatever was left out before them).
func TestTxFetcherAnonExcessIsNotForThePoolAndIsNoFault(t *testing.T) {
	r := newAnonRig(t, policyOf(5, 1, 3), 8) // nonces 0..7 anonymous, 8.. ordinary
	// the pool accepts the even nonces only
	r.answer = func(tx *types.Transaction) error {
		if tx.Nonce()%2 == 0 {
			return nil
		}
		return errors.New("refused")
	}
	// ordinary 8,9 first, then the 8 anonymous (5 get a token), then ordinary 10, 11
	var batch []*types.Transaction
	batch = append(batch, anonTxs(8, 2)...)
	batch = append(batch, anonTxs(0, 8)...)
	batch = append(batch, anonTxs(10, 2)...)
	require.NoError(t, r.f.Enqueue("A", batch, false))
	require.EqualValues(t, 2+5+2, r.passed.Load(), "three anonymous operations were left out")
	got := <-r.accepted
	var want []common.Hash
	for _, tx := range batch {
		// the anonymous nonces 0..4 had a token (5 of them), 5..7 had none
		if tx.Nonce()%2 == 0 && !(tx.Nonce() >= 5 && tx.Nonce() < 8) {
			want = append(want, tx.Hash())
		}
	}
	require.Equal(t, want, got, "the answers keep the place of their transactions")
	r.noDrop(t)
	// the bucket fills again with the time: two seconds, two tokens
	r.clock.add(2 * time.Second)
	before := r.passed.Load()
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 5), false))
	require.EqualValues(t, before+2, r.passed.Load())
}

func TestTxFetcherAnonAllExcessCallsNoPool(t *testing.T) {
	r := newAnonRig(t, policyOf(1, 1, 3), 1000)
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 1), false)) // takes the one token
	before := r.passed.Load()
	for i := 0; i < 20; i++ {
		require.NoError(t, r.f.Enqueue("A", anonTxs(10+i*10, 10), false))
	}
	require.Equal(t, before, r.passed.Load(), "a batch which is all excess is not given to the pool")
	r.noDrop(t)
	// refilled: one token a second
	r.clock.add(1100 * time.Millisecond)
	require.NoError(t, r.f.Enqueue("A", anonTxs(500, 3), false))
	require.EqualValues(t, before+1, r.passed.Load())
}

// The strikes: a proof the pool checked and refused is a strike; over the limit the peer is dropped, another peer is not.
func TestTxFetcherAnonBadProofsDropThePeer(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 3), 1000)
	r.answer = func(*types.Transaction) error {
		return fmt.Errorf("%w: %w", txpool.ErrAnonProof, errors.New("pairing"))
	}
	require.NoError(t, r.f.Enqueue("B", anonTxs(0, 3), false)) // three strikes: at the limit, not over
	r.noDrop(t)
	require.NoError(t, r.f.Enqueue("A", anonTxs(10, 3), false))
	r.noDrop(t)
	require.NoError(t, r.f.Enqueue("A", anonTxs(20, 3), false))
	select {
	case p := <-r.dropped:
		require.Equal(t, "A", p)
	case <-time.After(time.Second):
		t.Fatal("the peer with six failed proofs was not dropped")
	}
	// the strikes leak: a peer which waits is no worse than one which did not fail
	r.clock.add(time.Minute)
	require.NoError(t, r.f.Enqueue("B", anonTxs(30, 3), false))
	r.noDrop(t)
}

// A batch of junk is cut after a chunk of pairings, not after the whole batch.
func TestTxFetcherAnonBatchOfJunkIsCutAfterAChunk(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 3), 1000)
	r.answer = func(*types.Transaction) error { return txpool.ErrAnonProof }
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 100), false))
	select {
	case <-r.dropped:
	case <-time.After(time.Second):
		t.Fatal("not dropped")
	}
	require.EqualValues(t, anonChunk, r.passed.Load(), "the pool saw one chunk of the 100, not all")
}

// A refusal of the state is no strike, and neither is a tx which is not anonymous.
func TestTxFetcherOnlyFailedProofsAreStrikes(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 2), 50)
	errs := []error{txpool.ErrAnonGapped, txpool.ErrAnonPoolFull, txpool.ErrAnonUnderpriced, txpool.ErrAlreadyKnown, errors.New("nonce too low")}
	for i := 0; i < 20; i++ {
		e := errs[i%len(errs)]
		r.answer = func(*types.Transaction) error { return e }
		require.NoError(t, r.f.Enqueue("A", anonTxs(i, 1), false))
	}
	r.noDrop(t)
	// excess is no strike either
	r2 := newAnonRig(t, policyOf(1, 0.001, 2), 1000)
	for i := 0; i < 200; i++ {
		require.NoError(t, r2.f.Enqueue("A", anonTxs(i, 1), false))
	}
	r2.noDrop(t)
}

// An ordinary transaction takes no token and is never left out; a fetcher with no limit is as it was.
func TestTxFetcherAnonLimitLeavesOrdinaryTransactionsAlone(t *testing.T) {
	r := newAnonRig(t, policyOf(1, 0.001, 2), 0) // nothing is anonymous
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 600), false))
	require.EqualValues(t, 600, r.passed.Load())

	var passed atomic.Int64
	f := NewTxFetcher(nil, func(common.Hash, byte) error { return nil },
		func(txs []*types.Transaction) []error { passed.Add(int64(len(txs))); return make([]error, len(txs)) },
		func(string, []common.Hash) error { return nil }, func(string) {}, nil)
	f.SetAnonLimit(func(*types.Transaction) bool { return true }, nil, nil) // no limiter: no limit
	f.Start()
	defer f.Stop()
	require.NoError(t, f.Enqueue("A", anonTxs(0, 600), false))
	require.EqualValues(t, 600, passed.Load())
}

// The excess is in the second batch of 128 (the batches of Enqueue), and the strikes of a batch count in the next.
func TestTxFetcherAnonAcrossBatches(t *testing.T) {
	r := newAnonRig(t, policyOf(130, 0.001, 100), 1000)
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 300), false))
	require.EqualValues(t, 130, r.passed.Load(), "the burst of 130 spans the batch boundary at 128; the rest is excess")
	r.noDrop(t)
}

// A malformed operation among the ones which had a token, and excess after it: the peer is dropped for the malformed one.
func TestTxFetcherAnonMalformedAmongExcess(t *testing.T) {
	r := newAnonRig(t, policyOf(2, 0.001, 5), 1000)
	r.answer = func(tx *types.Transaction) error {
		if tx.Nonce() == 1 {
			return fmt.Errorf("%w: %w", txpool.ErrAnonMalformed, errors.New("coin"))
		}
		return nil
	}
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 6), false)) // tokens for nonces 0 and 1; 2..5 are excess
	select {
	case p := <-r.dropped:
		require.Equal(t, "A", p)
	case <-time.After(time.Second):
		t.Fatal("not dropped for the malformed operation")
	}
}

// Many peers at once, with drops and the clock moving, under -race.
func TestTxFetcherAnonParallelPeers(t *testing.T) {
	r := newAnonRig(t, policyOf(20, 50, 4), 100000)
	r.answer = func(tx *types.Transaction) error {
		if tx.Nonce()%3 == 0 {
			return txpool.ErrAnonProof
		}
		return nil
	}
	var wg sync.WaitGroup
	for p := 0; p < 8; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				_ = r.f.Enqueue(fmt.Sprint("peer", p), anonTxs(p*10000+i*10, 10), i%2 == 0)
				if i%7 == 0 {
					r.clock.add(100 * time.Millisecond)
					_ = r.f.Drop(fmt.Sprint("peer", p))
				}
			}
		}(p)
	}
	wg.Wait()
	for len(r.dropped) > 0 {
		<-r.dropped
	}
}

// Excess and skipped transactions are not taken for delivered: their hashes are not in the answers, so the fetcher keeps the announcements
// of the other peers for them (and asks for them there), and purges the ones it accepted.
func TestTxFetcherAnonExcessIsNotTakenForDelivered(t *testing.T) {
	txs := anonTxs(0, 5)
	var hashes []common.Hash
	var kinds []byte
	var sizes []uint32
	all := map[string][]announce{"honest": {}}
	for _, tx := range txs {
		hashes = append(hashes, tx.Hash())
		kinds = append(kinds, tx.Type())
		sizes = append(sizes, uint32(tx.Size()))
		all["honest"] = append(all["honest"], announce{tx.Hash(), tx.Type(), uint32(tx.Size())})
	}
	testTransactionFetcherParallel(t, txFetcherTest{
		init: func() *TxFetcher {
			f := NewTxFetcher(nil, func(common.Hash, byte) error { return nil },
				func(txs []*types.Transaction) []error { return make([]error, len(txs)) },
				func(string, []common.Hash) error { return nil }, nil, nil)
			f.SetAnonLimit(func(*types.Transaction) bool { return true }, txpool.NewAnonLimiter(policyOf(2, 0.0001, 3), nil), nil)
			return f
		},
		steps: []interface{}{
			doTxNotify{peer: "honest", hashes: hashes, types: kinds, sizes: sizes},
			isWaiting(all),
			// the flooder sends all five: two have a token and are accepted (the announcements for them are purged), three are excess
			doTxEnqueue{peer: "flooder", txs: txs, direct: false},
			isWaiting(map[string][]announce{"honest": all["honest"][2:]}),
		},
	})
}

// A peer which comes back before its strikes leaked is served no anonymous operation, and is dropped at once; an ordinary transaction of
// the same batch still goes to the pool.
func TestTxFetcherAnonPeerOverTheScoreIsSkippedOnReturn(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 3), 50)
	r.answer = func(tx *types.Transaction) error {
		if tx.Nonce() < 50 {
			return txpool.ErrAnonProof
		}
		return nil
	}
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 16), false))
	select {
	case <-r.dropped:
	case <-time.After(time.Second):
		t.Fatal("not dropped")
	}
	before := r.passed.Load()
	batch := append(anonTxs(0, 5), anonTxs(100, 3)...) // five anonymous, three ordinary
	require.NoError(t, r.f.Enqueue("A", batch, false))
	select {
	case <-r.dropped:
	case <-time.After(time.Second):
		t.Fatal("the peer which came back over the score was not dropped again")
	}
	require.EqualValues(t, before+3, r.passed.Load(), "no anonymous operation reached the pool, the ordinary ones did")
}

// A static or trusted peer is never dropped for its score; it has the rate, as every peer has.
func TestTxFetcherAnonExemptPeerIsNotDropped(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 3), 100000)
	r.answer = func(*types.Transaction) error { return txpool.ErrAnonWasted }
	require.NoError(t, r.f.Enqueue("exempt", anonTxs(0, 100), false))
	r.noDrop(t)
	require.EqualValues(t, 100, r.passed.Load(), "all of it went to the pool")
	require.NoError(t, r.f.Enqueue("other", anonTxs(1000, 100), false))
	select {
	case p := <-r.dropped:
		require.Equal(t, "other", p)
	case <-time.After(time.Second):
		t.Fatal("another peer with the same refusals was not dropped")
	}
}

// A refusal after the proof was checked and paid for is a strike (ErrAnonWasted), like a failed proof.
func TestTxFetcherAnonWastedProofsAreStrikes(t *testing.T) {
	r := newAnonRig(t, policyOf(1000, 1000, 3), 1000)
	r.answer = func(*types.Transaction) error {
		return fmt.Errorf("%w: %w", txpool.ErrAnonWasted, txpool.ErrAnonGapped)
	}
	require.NoError(t, r.f.Enqueue("A", anonTxs(0, 16), false))
	select {
	case p := <-r.dropped:
		require.Equal(t, "A", p)
	case <-time.After(time.Second):
		t.Fatal("not dropped")
	}
}
