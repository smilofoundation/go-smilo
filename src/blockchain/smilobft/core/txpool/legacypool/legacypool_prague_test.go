package legacypool

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func pragueTestPoolConfig(pragueTime *uint64) *params.ChainConfig {
	cpy := *eip1559Config
	cpy.ShanghaiTime = new(uint64)
	cpy.CancunTime = new(uint64)
	cpy.PragueTime = pragueTime
	return &cpy
}

func newPraguePool(config *params.ChainConfig) *LegacyPool {
	statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
	blockchain := newTestBlockChain(1000000, statedb, new(event.Feed))
	return NewTxPool(testTxPoolConfig, config, blockchain)
}

func pragueFund(pool *LegacyPool, key *ecdsa.PrivateKey) common.Address {
	addr := crypto.PubkeyToAddress(key.PublicKey)
	pool.mu.Lock()
	pool.currentState.AddBalance(addr, uint256.NewInt(100000000000), big.NewInt(1), tracing.BalanceChangeUnspecified)
	pool.mu.Unlock()
	return addr
}

func setCodeTransaction(config *params.ChainConfig, nonce uint64, gas uint64, key *ecdsa.PrivateKey, data []byte, authorities ...*ecdsa.PrivateKey) *types.Transaction {
	var auths []types.SetCodeAuthorization
	for _, authority := range authorities {
		auth, _ := types.SignSetCode(authority, types.SetCodeAuthorization{
			ChainID: *uint256.MustFromBig(config.ChainID), Address: common.Address{0xde, 0x1e}, Nonce: 0,
		})
		auths = append(auths, auth)
	}
	tx, err := types.SignNewTx(key, types.LatestSignerForChainID(config.ChainID), &types.SetCodeTx{
		ChainID: uint256.MustFromBig(config.ChainID), Nonce: nonce, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(100),
		Gas: gas, To: common.Address{0xbb}, Value: uint256.NewInt(1), Data: data, AuthList: auths,
	})
	if err != nil {
		panic(err)
	}
	return tx
}

// The pool takes the set code transactions of the Prague fork (EIP-7702) and nothing before it, refuses the ones
// without authorization or with a gas limit below what they cost, and the data floor (EIP-7623) is part of the cost.
func TestPragueSetCodeTransactionAdmission(t *testing.T) {
	config := pragueTestPoolConfig(new(uint64))
	pool := newPraguePool(config)
	defer pool.Stop()
	senderKey, _ := crypto.GenerateKey()
	authKey, _ := crypto.GenerateKey()
	pragueFund(pool, senderKey)

	if !pool.Filter(setCodeTransaction(config, 0, 100000, senderKey, nil, authKey)) {
		t.Fatal("the pool has to take the set code transactions")
	}
	// a transaction with an authorization: 21000 + 25000 per authorization
	if err := pool.addRemoteSync(setCodeTransaction(config, 0, 40000, senderKey, nil, authKey)); !errors.Is(err, core.ErrIntrinsicGas) {
		t.Fatalf("a set code transaction below its intrinsic gas: have %v, want %v", err, core.ErrIntrinsicGas)
	}
	if err := pool.addRemoteSync(setCodeTransaction(config, 0, 100000, senderKey, nil)); !errors.Is(err, core.ErrEmptyAuthList) {
		t.Fatalf("a set code transaction without authorization: have %v, want %v", err, core.ErrEmptyAuthList)
	}
	// the data floor: 1000 bytes which are not zero cost 21000 + 1000*4*10 = 61000, the intrinsic gas of the transaction is
	// 21000 + 16000 + 25000
	data := make([]byte, 1000)
	for i := range data {
		data[i] = 0xff
	}
	if err := pool.addRemoteSync(setCodeTransaction(config, 0, 66000, senderKey, data, authKey)); err != nil {
		t.Fatalf("a set code transaction which pays the floor: %v", err)
	}
	floorKey, _ := crypto.GenerateKey()
	pragueFund(pool, floorKey)
	plain := func(nonce, gas uint64) *types.Transaction {
		tx, _ := types.SignNewTx(floorKey, types.LatestSignerForChainID(config.ChainID), &types.DynamicFeeTx{
			ChainID: config.ChainID, Nonce: nonce, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(100), Gas: gas, To: &common.Address{0xbb}, Data: data,
		})
		return tx
	}
	if err := pool.addRemoteSync(plain(0, 40000)); !errors.Is(err, core.ErrFloorDataGas) {
		t.Fatalf("a transaction below the data floor: have %v, want %v", err, core.ErrFloorDataGas)
	}
	if err := pool.addRemoteSync(plain(0, 61000)); err != nil {
		t.Fatalf("a transaction at the data floor: %v", err)
	}

	// before the fork the type is refused, and so is any data floor
	before := pragueTestPoolConfig(nil)
	oldPool := newPraguePool(before)
	defer oldPool.Stop()
	pragueFund(oldPool, senderKey)
	if err := oldPool.addRemoteSync(setCodeTransaction(before, 0, 100000, senderKey, nil, authKey)); err == nil {
		t.Fatal("a set code transaction before the Prague fork was accepted")
	}
	oldKey, _ := crypto.GenerateKey()
	pragueFund(oldPool, oldKey)
	tx, _ := types.SignNewTx(oldKey, types.LatestSignerForChainID(before.ChainID), &types.DynamicFeeTx{
		ChainID: before.ChainID, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(100), Gas: 40000, To: &common.Address{0xbb}, Data: data,
	})
	if err := oldPool.addRemoteSync(tx); err != nil {
		t.Fatalf("before the Prague fork there is no data floor: %v", err)
	}
}

// An account which delegates its code, or which an authorization of a pooled transaction is for, has one transaction in
// flight: a transaction of the authority could else change what the authorization needs (its nonce, its balance).
func TestPragueSetCodePoolRestrictions(t *testing.T) {
	config := pragueTestPoolConfig(new(uint64))
	pool := newPraguePool(config)
	defer pool.Stop()
	var (
		senderKey, _    = crypto.GenerateKey()
		authKey, _      = crypto.GenerateKey()
		delegatedKey, _ = crypto.GenerateKey()
	)
	sender := pragueFund(pool, senderKey)
	authority := pragueFund(pool, authKey)
	delegated := pragueFund(pool, delegatedKey)
	_ = sender

	// the authority has more than one transaction in the pool: it can not be the authority of another one
	authTx := dynamicFeeTx(0, 100000, big.NewInt(100), big.NewInt(2), authKey)
	if err := pool.addRemoteSync(authTx); err != nil {
		t.Fatal(err)
	}
	if err := pool.addRemoteSync(dynamicFeeTx(1, 100000, big.NewInt(100), big.NewInt(2), authKey)); err != nil {
		t.Fatal(err)
	}
	if err := pool.addRemoteSync(setCodeTransaction(config, 0, 100000, senderKey, nil, authKey)); !errors.Is(err, ErrAuthorityReserved) {
		t.Fatalf("an authority with transactions in the pool: have %v, want %v", err, ErrAuthorityReserved)
	}
	// an authority with one transaction in the pool is accepted, whatever the order of admission (go-ethereum #31373)
	oneKey, _ := crypto.GenerateKey()
	pragueFund(pool, oneKey)
	if err := pool.addRemoteSync(dynamicFeeTx(0, 100000, big.NewInt(100), big.NewInt(2), oneKey)); err != nil {
		t.Fatal(err)
	}
	if err := pool.addRemoteSync(setCodeTransaction(config, 1, 100000, senderKey, nil, oneKey)); err != nil {
		t.Fatalf("an authority with one transaction in the pool: %v", err)
	}
	// an authority which has no transaction: accepted, and the pool tracks it
	freshKey, _ := crypto.GenerateKey()
	fresh := pragueFund(pool, freshKey)
	good := setCodeTransaction(config, 0, 100000, senderKey, nil, freshKey)
	if err := pool.addRemoteSync(good); err != nil {
		t.Fatal(err)
	}
	if got := pool.all.auths[fresh]; len(got) != 1 || got[0] != good.Hash() {
		t.Fatalf("the authority is not tracked: %v", got)
	}
	// ... and then it has one transaction in flight only: the first goes through, the second does not, and the
	// transaction of the same nonce replaces
	first := dynamicFeeTx(0, 100000, big.NewInt(100), big.NewInt(2), freshKey)
	if err := pool.addRemoteSync(first); err != nil {
		t.Fatalf("the first transaction of an authority: %v", err)
	}
	if err := pool.addRemoteSync(dynamicFeeTx(1, 100000, big.NewInt(100), big.NewInt(2), freshKey)); !errors.Is(err, txpool.ErrInflightTxLimitReached) {
		t.Fatalf("a second transaction of an authority: have %v, want %v", err, txpool.ErrInflightTxLimitReached)
	}
	if err := pool.addRemoteSync(dynamicFeeTx(0, 100000, big.NewInt(1000), big.NewInt(500), freshKey)); err != nil {
		t.Fatalf("the replacement of the transaction in flight: %v", err)
	}
	// when the transaction which names the authority leaves the pool, the authority is not tracked any more
	pool.mu.Lock()
	pool.removeTx(good.Hash(), true, true)
	pool.mu.Unlock()
	if got := pool.all.auths[fresh]; len(got) != 0 {
		t.Fatalf("the authority is still tracked: %v", got)
	}

	// an account which delegates its code has one transaction in flight
	pool.mu.Lock()
	pool.currentState.SetCode(delegated, types.AddressToDelegation(common.Address{0xde, 0x1e}))
	pool.mu.Unlock()
	// a transaction with a gapped nonce is refused: nothing could unlock the sender
	if err := pool.addRemoteSync(dynamicFeeTx(2, 100000, big.NewInt(100), big.NewInt(2), delegatedKey)); !errors.Is(err, ErrOutOfOrderTxFromDelegated) {
		t.Fatalf("a gapped transaction of a delegated account: have %v, want %v", err, ErrOutOfOrderTxFromDelegated)
	}
	if err := pool.addRemoteSync(dynamicFeeTx(0, 100000, big.NewInt(100), big.NewInt(2), delegatedKey)); err != nil {
		t.Fatalf("the first transaction of a delegated account: %v", err)
	}
	if err := pool.addRemoteSync(dynamicFeeTx(1, 100000, big.NewInt(100), big.NewInt(2), delegatedKey)); !errors.Is(err, txpool.ErrInflightTxLimitReached) {
		t.Fatalf("a second transaction of a delegated account: have %v, want %v", err, txpool.ErrInflightTxLimitReached)
	}
	_ = authority
	if err := validateTxPoolInternals(pool); err != nil {
		t.Fatalf("pool internal state corrupted: %v", err)
	}
}

// The hash of a replaced set code transaction is removed from the tracker of every authority it named, and an
// authority which a transaction names twice is tracked once (go-ethereum #31249).
func TestPragueSetCodeAuthorityTrackerRemoval(t *testing.T) {
	config := pragueTestPoolConfig(new(uint64))
	pool := newPraguePool(config)
	defer pool.Stop()

	var senders []*ecdsa.PrivateKey
	for i := 0; i < 10; i++ {
		var (
			senderKey, _ = crypto.GenerateKey()
			a, _         = crypto.GenerateKey()
			b, _         = crypto.GenerateKey()
			c, _         = crypto.GenerateKey()
		)
		pragueFund(pool, senderKey)
		for _, k := range []*ecdsa.PrivateKey{a, b, c} {
			pragueFund(pool, k)
		}
		// the authority a is named twice
		if err := pool.addRemoteSync(setCodeTransaction(config, 0, 250000, senderKey, nil, a, b, c, a)); err != nil {
			t.Fatalf("sender %d: %v", i, err)
		}
		senders = append(senders, senderKey)
	}
	for addr, hashes := range pool.all.auths {
		if len(hashes) != 1 {
			t.Fatalf("authority %v is tracked %d times, want 1", addr, len(hashes))
		}
	}
	if len(pool.all.auths) != 30 {
		t.Fatalf("tracked authorities: have %d, want 30", len(pool.all.auths))
	}
	// the transaction of the same nonce, with a higher price, replaces the first one
	repl := dynamicFeeTx(0, 100000, big.NewInt(1000), big.NewInt(500), senders[0])
	if err := pool.addRemoteSync(repl); err != nil {
		t.Fatalf("replacement: %v", err)
	}
	if len(pool.all.auths) != 27 {
		t.Fatalf("tracked authorities after the replacement: have %d, want 27", len(pool.all.auths))
	}
	for addr, hashes := range pool.all.auths {
		for _, hash := range hashes {
			if pool.all.Get(hash) == nil {
				t.Fatalf("dangling authority %v, missing transaction %v", addr, hash)
			}
		}
	}
	if err := validateTxPoolInternals(pool); err != nil {
		t.Fatalf("pool internal state corrupted: %v", err)
	}
}

// A set code transaction which the chain has included changes the account of its sender: the nonce moves, and the
// code is a delegation. The pool follows it on the reset, and the account has one transaction in flight only for as
// long as the code is a delegation or an authorization of the pool names it (go-ethereum #31206).
func TestPragueSetCodeTransactionsReorg(t *testing.T) {
	config := pragueTestPoolConfig(new(uint64))
	statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
	blockchain := newTestBlockChain(1000000, statedb, new(event.Feed))
	pool := NewTxPool(testTxPoolConfig, config, blockchain)
	defer pool.Stop()

	keyA, _ := crypto.GenerateKey()
	addrA := pragueFund(pool, keyA)
	sign := func(address common.Address, nonce uint64) types.SetCodeAuthorization {
		auth, _ := types.SignSetCode(keyA, types.SetCodeAuthorization{
			ChainID: *uint256.MustFromBig(config.ChainID), Address: address, Nonce: nonce,
		})
		return auth
	}
	setCode := func(nonce uint64, auths []types.SetCodeAuthorization) *types.Transaction {
		return types.MustSignNewTx(keyA, types.LatestSignerForChainID(config.ChainID), &types.SetCodeTx{
			ChainID: uint256.MustFromBig(config.ChainID), Nonce: nonce, GasTipCap: uint256.NewInt(3), GasFeeCap: uint256.NewInt(100),
			Gas: 250000, To: common.Address{}, Value: uint256.NewInt(100), AuthList: auths,
		})
	}
	// an authorization for 0x42
	auth := sign(common.Address{0x42}, 0)
	authList := []types.SetCodeAuthorization{auth}
	if err := pool.addRemoteSync(setCode(0, authList)); err != nil {
		t.Fatalf("failed to add the set code transaction: %v", err)
	}
	// the chain moves: the transaction is included
	blockchain.statedb.SetNonce(addrA, 1)
	blockchain.statedb.SetCode(addrA, types.AddressToDelegation(auth.Address))
	<-pool.requestReset(nil, nil)
	// an authorization for 0x00
	authList = append(authList, sign(common.Address{}, 0))
	if err := pool.addRemoteSync(setCode(1, authList)); err != nil {
		t.Fatalf("failed to add the second set code transaction: %v", err)
	}
	// the account delegates its code and has a transaction in flight
	if err := pool.addRemoteSync(pricedTransaction(2, 100000, big.NewInt(1000), keyA)); !errors.Is(err, txpool.ErrInflightTxLimitReached) {
		t.Fatalf("unexpected error %v, expecting %v", err, txpool.ErrInflightTxLimitReached)
	}
	// the chain moves: the delegation is cleared
	blockchain.statedb.SetNonce(addrA, 2)
	blockchain.statedb.SetCode(addrA, nil)
	<-pool.requestReset(nil, nil)
	// now the account can have two transactions
	if err := pool.addRemoteSync(pricedTransaction(2, 100000, big.NewInt(1000), keyA)); err != nil {
		t.Fatalf("failed to add a transaction: %v", err)
	}
	if err := pool.addRemoteSync(pricedTransaction(3, 100000, big.NewInt(1000), keyA)); err != nil {
		t.Fatalf("failed to add a transaction: %v", err)
	}
}
