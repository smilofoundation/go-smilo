package legacypool

import (
	"errors"
	"fmt"
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The anonymous operations of a stage B chain (register, exit, bond, unshield: docs/zbft-stage-b.md, the carrier) are valid transactions
// or none: the pool keeps only the ones which are valid now, and executable now (no nonce gap, the sender pays the gas), so a flood of junk
// cannot fill it, and for each nullifier the one which pays most. The checks go from the cheap to the dear: the shape (no state, no lock), the
// proof (3 ms or more: read from a state of its own and kept in the cache of the verifier, before the lock is taken), then, under the lock,
// the whole rule on the state of the pool (the cache answers the proof).

// anonBadSize is how many junk transactions the pool remembers by hash (so that a transaction which is relayed again and again is not
// verified again and again).
const anonBadSize = 1024

// anonBadSet remembers the transactions which failed. A failure which does not depend on the state (the shape) is kept for good; one which
// does (the proof against the inputs of the head) only while the head is the same: a node a block behind must not refuse for ever a
// transaction which is valid on the head it has not reached yet.
type anonBadSet struct {
	mu    sync.Mutex
	errs  map[common.Hash]anonBad
	order []common.Hash
}

type anonBad struct {
	err    error
	root   common.Hash // the state root of the head the failure was seen on
	byRoot bool        // false for a failure which does not depend on the state
}

func (s *anonBadSet) get(h, root common.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.errs[h]
	if !ok || (e.byRoot && e.root != root) {
		return nil
	}
	return e.err
}

func (s *anonBadSet) put(h, root common.Hash, byRoot bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.errs == nil {
		s.errs = make(map[common.Hash]anonBad, anonBadSize)
	}
	if _, ok := s.errs[h]; ok {
		s.errs[h] = anonBad{err, root, byRoot}
		return
	}
	if len(s.order) >= anonBadSize {
		delete(s.errs, s.order[0])
		s.order = s.order[1:]
	}
	s.errs[h] = anonBad{err, root, byRoot}
	s.order = append(s.order, h)
}

// isAnonymous says whether the transaction is a public call of the reserved account with the operation byte of an anonymous operation, on a
// stage B chain.
func (pool *LegacyPool) isAnonymous(tx *types.Transaction) bool {
	return vm.IsAnonymousTx(pool.chainconfig, tx)
}

// anonLaneCap is how many operations of a lane the pool keeps: four blocks of the lane (more could not be in a block soon, and the bound is
// what keeps the work of a flood, and of the check at every new head, small). Each lane has its own, so a flood of one kind cannot keep
// the other out of the pool.
func (pool *LegacyPool) anonLaneCap(lane uint8) int {
	b := pool.chainconfig.ZBFT.StageB
	if lane == staking.LaneRegister {
		return int(4 * b.AnonRegistersOrDefault())
	}
	return int(4 * b.AnonOtherOrDefault())
}

// anonError gives the error of the pool for an error of the rule: the ones which do not depend on the state say so (the peer is dropped).
func anonError(err error) error {
	if errors.Is(err, vm.ErrAnonMalformed) {
		return fmt.Errorf("%w: %w", txpool.ErrAnonMalformed, err)
	}
	return err
}

// validateAnonBasics is the check of an anonymous operation which needs no lock: the shape, the nonce and the funds of the sender on the head
// (a transaction nobody can pay for costs no pairing), and the proof against the head of the chain. intrGas is the intrinsic gas of the
// transaction (it is paid before the operation runs).
func (pool *LegacyPool) validateAnonBasics(tx *types.Transaction, from common.Address, intrGas uint64) error {
	if !pool.isAnonymous(tx) {
		return nil
	}
	head := pool.chain.CurrentBlock()
	var root common.Hash
	if head != nil {
		root = head.Root
	}
	if err := pool.anonBad.get(tx.Hash(), root); err != nil {
		return err
	}
	if err := vm.StageBTxShape(pool.chainconfig, tx.Data(), tx.Value(), tx.Gas()-intrGas); err != nil {
		err = anonError(err)
		pool.anonBad.put(tx.Hash(), root, false, err)
		return err
	}
	if head == nil {
		return nil
	}
	db, _, err := pool.chain.StateAt(head.Root)
	if err != nil {
		return nil // the check under the lock has the state of the pool
	}
	if db.GetNonce(from) > tx.Nonce() {
		return core.ErrNonceTooLow
	}
	if db.GetBalance(from).ToBig().Cmp(tx.Cost()) < 0 {
		return core.ErrInsufficientFunds
	}
	// what the pool will refuse without the proof is refused before it: the nullifier of a pooled one which this does not outbid, a lane which
	// is full; the state checks of the nullifier and the root are in VerifyStageBProof, before the pairing. (A nonce gap is not looked at
	// here: a wallet sends the transactions of a batch in order, and the batch is checked before any of it is pooled; the check under the
	// lock refuses a gap, and the proof paid for then is a strike, ErrAnonWasted.)
	if _, err := pool.anonPlan(tx, from); err != nil {
		return err
	}
	if err := vm.VerifyStageBProof(db, pool.chainconfig, from, tx.Data(), head.Number.Uint64()+1); err != nil {
		// a proof which was checked and failed says so (the peer which relays many is scored), and so does the answer kept for the hash
		if errors.Is(err, ledger.ErrProof) {
			err = fmt.Errorf("%w: %w", txpool.ErrAnonProof, err)
		}
		pool.anonBad.put(tx.Hash(), root, true, err)
		return err
	}
	return nil
}

// validateAnon is the whole rule on the state of the pool, with the lock held: the sender can have the transaction in the next block
// (no nonce gap: the transactions of the sender which are queued and fill the gap count) and the operation is valid on the state of the head
// for the block after it. (The lane of the next block is empty on the head, so the lanes are not looked at here: they bind a block, and
// the pool keeps several blocks of operations.)
func (pool *LegacyPool) validateAnon(tx *types.Transaction, from common.Address) error {
	if !pool.isAnonymous(tx) {
		return nil
	}
	if pool.isGapped(from, tx) {
		return txpool.ErrAnonGapped
	}
	intrGas, err := core.IntrinsicGas(tx.Data(), tx.AccessList(), tx.SetCodeAuthorizations(), false, true, pool.istanbul.Load(), pool.shanghai.Load())
	if err != nil {
		return err
	}
	head := pool.currentHead.Load()
	if head == nil {
		head = pool.chain.CurrentBlock()
	}
	if err := vm.CheckStageBTx(pool.currentState, pool.chainconfig, from, tx.Data(), tx.Value(), tx.Gas()-intrGas, head.Number.Uint64()+1); err != nil {
		return anonError(err)
	}
	return nil
}

// anonPlan says which pooled transactions the new anonymous operation takes the place of, once it is in: the one which spends the same
// nullifier (the new one must pay the price bump over it; the same sender may not move it to another nonce), or, when the lane of the pool
// is full, the cheapest of the lane if the new one pays more. ErrAnonUnderpriced or ErrAnonPoolFull when it takes no place. They are removed
// by the caller after the new one is in the pool, never before.
func (pool *LegacyPool) anonPlan(tx *types.Transaction, from common.Address) ([]*types.Transaction, error) {
	nf, _ := anonNullifierOf(tx, pool.chainconfig.ChainID)
	if holder := pool.all.anonHolder(nf); holder != nil {
		if hf, _ := types.Sender(pool.signer, holder); hf == from && holder.Nonce() != tx.Nonce() {
			return nil, fmt.Errorf("%w: the sender holds it at nonce %d", txpool.ErrAnonUnderpriced, holder.Nonce())
		}
		if !pricesBump(holder, tx, pool.config.PriceBump) {
			return nil, txpool.ErrAnonUnderpriced
		}
		return []*types.Transaction{holder}, nil
	}
	lane := vm.StageBLane(tx.Data()[0])
	var (
		inLane   int
		cheapest *types.Transaction
	)
	for _, h := range pool.all.anonHashes() {
		t := pool.all.Get(h)
		if t == nil || vm.StageBLane(t.Data()[0]) != lane {
			continue
		}
		inLane++
		// (not one of the sender: moving its later transactions into a gap is no way to make room)
		if tf, _ := types.Sender(pool.signer, t); tf != from && (cheapest == nil || t.GasFeeCapCmp(cheapest) < 0) {
			cheapest = t
		}
	}
	if inLane < pool.anonLaneCap(lane) {
		return nil, nil
	}
	if cheapest != nil && tx.GasFeeCapCmp(cheapest) > 0 {
		return []*types.Transaction{cheapest}, nil
	}
	return nil, txpool.ErrAnonPoolFull
}

// pricesBump says whether tx pays at least the bump (percent) more than old, in the fee cap and in the tip.
func pricesBump(old, tx *types.Transaction, bump uint64) bool {
	need := func(v *big.Int) *big.Int {
		n := new(big.Int).Mul(v, new(big.Int).SetUint64(bump))
		return n.Div(n, big.NewInt(100)).Add(n, v)
	}
	return tx.GasTipCap().Cmp(need(old.GasTipCap())) >= 0 && tx.GasFeeCap().Cmp(need(old.GasFeeCap())) >= 0 &&
		(tx.GasTipCapCmp(old) > 0 || tx.GasFeeCapCmp(old) > 0)
}

// sweepAnon checks every pooled anonymous operation again on the state of the new head, and drops the ones which are not valid any more (the
// nullifier was spent by a block, the window closed, the root left the ring, the lane of the next block...). The proofs are in the cache of
// the verifier, so a sweep costs the cheap checks. The lock is held.
func (pool *LegacyPool) sweepAnon() {
	if pool.chainconfig.ZBFT == nil || pool.chainconfig.ZBFT.StageB == nil {
		return
	}
	head := pool.currentHead.Load()
	if head == nil {
		return
	}
	for _, h := range pool.all.anonHashes() {
		tx := pool.all.Get(h)
		if tx == nil {
			continue
		}
		from, _ := types.Sender(pool.signer, tx)
		intrGas, err := core.IntrinsicGas(tx.Data(), tx.AccessList(), tx.SetCodeAuthorizations(), false, true, pool.istanbul.Load(), pool.shanghai.Load())
		if err == nil {
			err = vm.CheckStageBTx(pool.currentState, pool.chainconfig, from, tx.Data(), tx.Value(), tx.Gas()-intrGas, head.Number.Uint64()+1)
		}
		if err != nil {
			log.Debug("Dropping an anonymous operation which is not valid any more", "hash", h, "err", err)
			pool.removeTx(h, true, true)
		}
	}
}

// removeSupersededAnon drops the transactions which a new anonymous operation took the place of (the same nullifier, or the cheapest of a full lane).
func (pool *LegacyPool) removeSupersededAnon(old []*types.Transaction) {
	for _, tx := range old {
		pool.removeTx(tx.Hash(), true, true)
	}
}

// anonNullifierOf is the nullifier a transaction spends, if it is a public call of the reserved account with the operation byte of an
// anonymous operation (the first word of its calldata).
func anonNullifierOf(tx *types.Transaction, chainID *big.Int) (common.Hash, bool) {
	if to := tx.To(); to == nil || *to != params.ZBFTStakingAddress || tx.IsPrivateOn(chainID) || len(tx.Data()) == 0 {
		return common.Hash{}, false
	}
	return ledger.NullifierOf(tx.Data()[0], tx.Data()[1:])
}
