package core

import (
	"errors"
	"math/big"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A party runs a private transaction up to its gas limit and the others run nothing, so what a block takes from a
// party is bound only when the block keeps the gas limits of its private transactions (#294).

// boundNode is one of the four kinds of node of #291.
type boundNode struct {
	name  string
	vault private.BlackboxVault
	party bool
}

func boundNodes(payload []byte) []boundNode {
	stub := func(answers ...interface{}) private.BlackboxVault {
		return &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": answers}}
	}
	return []boundNode{
		{name: "party", vault: stub(payload, nil), party: true},
		{name: "not a party", vault: stub([]byte{}, nil)},
		{name: "vault which fails", vault: stub(nil, errors.New("vault is down"))},
		{name: "no vault"},
	}
}

// boundTx is one transaction of a block of a test: public (a transfer of nothing to agreeTarget) or private.
type boundTx struct {
	private bool
	gas     uint64
}

type boundResult struct {
	errs    []error // the error of each transaction, and no more after the first
	pool    uint64  // what is left of the pool
	used    uint64  // the gas used of the block
	private *state.StateDB
	public  *state.StateDB
}

// runBound applies the transactions one after the other, as a block does, to a node of the given kind.
func runBound(t *testing.T, n boundNode, blockGas uint64, config *params.ChainConfig, setup func(private *state.StateDB), txs []boundTx) boundResult {
	t.Helper()
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = n.vault

	public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	privateState, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)
	if setup != nil && n.party {
		setup(privateState)
	}
	public.IntermediateRoot(false)
	privateState.IntermediateRoot(false)

	cfg := *params.SmiloTestChainConfig
	if config != nil {
		cfg = *config
	}
	header := &types.Header{Number: big.NewInt(1), Time: 1, Difficulty: big.NewInt(1), GasLimit: blockGas, BaseFee: big.NewInt(0)}
	pool := new(GasPool).AddGas(blockGas)
	coinbase := agreeCoinbase
	used := new(uint64)
	hash := common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475")

	res := boundResult{private: privateState, public: public}
	for i, c := range txs {
		var tx *types.Transaction
		if c.private {
			tx = types.NewTransaction(uint64(i), agreeContract, new(big.Int), c.gas, new(big.Int), hash)
			tx.SetPrivate()
			tx = signAgree(t, tx, types.QuorumPrivateTxSigner{}, agreeKey)
		} else {
			tx = types.NewTransaction(uint64(i), agreeTarget, new(big.Int), c.gas, new(big.Int), nil)
			tx, err = types.SignTx(tx, types.MakeSigner(&cfg, header.Number, header.Time), agreeKey)
			require.NoError(t, err)
		}
		public.SetTxContext(tx.Hash(), i)
		privateState.SetTxContext(tx.Hash(), i)
		_, _, err := ApplyTransaction(&cfg, nil, &coinbase, pool, public, privateState, header, tx, used, vm.Config{})
		res.errs = append(res.errs, err)
		if err != nil {
			break
		}
	}
	res.pool, res.used = pool.Gas(), *used
	return res
}

// The gas limits of the private transactions of a block add up to at most what the block has, whatever the node.
func TestPrivateGasLimitsTogetherFitTheBlock(t *testing.T) {
	const block = uint64(1_000_000)
	cases := []struct {
		name string
		txs  []boundTx
		// fits: how many of the transactions the block takes
		fits int
		pool uint64
	}{
		{name: "two of 60%", txs: []boundTx{{true, 600_000}, {true, 600_000}}, fits: 1, pool: 400_000},
		{name: "two of 50%", txs: []boundTx{{true, 500_000}, {true, 500_000}}, fits: 2, pool: 0},
		{name: "the sum is one more than the block", txs: []boundTx{{true, 500_000}, {true, 500_001}}, fits: 1, pool: 500_000},
		{name: "many of 100%", txs: []boundTx{{true, block}, {true, block}, {true, block}}, fits: 1, pool: 0},
		{name: "a public one after a private one gets what is left", txs: []boundTx{{true, 600_000}, {false, 21_000}}, fits: 2, pool: 400_000 - 21_000},
		{name: "a public one with more than what is left is refused", txs: []boundTx{{true, 600_000}, {false, 400_001}}, fits: 1, pool: 400_000},
		{name: "a private one after a public one gets what is left", txs: []boundTx{{false, 21_000}, {true, block - 21_000}}, fits: 2, pool: 0},
		{name: "a private one with more than what is left is refused", txs: []boundTx{{false, 21_000}, {true, block - 21_000 + 1}}, fits: 1, pool: block - 21_000},
		{name: "a limit above the block", txs: []boundTx{{true, block + 1}}, fits: 0, pool: block},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, n := range boundNodes(common.FromHex("0x01")) {
				res := runBound(t, n, block, nil, nil, c.txs)
				if c.fits < len(c.txs) {
					require.Len(t, res.errs, c.fits+1, n.name)
					require.Error(t, res.errs[c.fits], n.name)
					assert.True(t, errors.Is(res.errs[c.fits], ErrGasLimitReached), "%s: %v", n.name, res.errs[c.fits])
				} else {
					require.Len(t, res.errs, c.fits, n.name)
					require.NoError(t, res.errs[c.fits-1], n.name)
				}
				assert.Equal(t, c.pool, res.pool, "the pool of %s", n.name)
				// the gas used which the header has is the public gas only
				var public uint64
				for _, tx := range c.txs[:c.fits] {
					if !tx.private {
						public += tx.gas
					}
				}
				assert.Equal(t, public, res.used, "the gas used of %s", n.name)
			}
		})
	}
}

// What a block with no private transaction has in its pool does not change.
func TestAPublicBlockKeepsItsPool(t *testing.T) {
	res := runBound(t, boundNodes(nil)[3], 1_000_000, nil, nil, []boundTx{{false, 100_000}, {false, 100_000}})
	require.NoError(t, res.errs[0])
	require.NoError(t, res.errs[1])
	// a transfer uses 21000 gas, and the rest of the limit goes back to the pool
	assert.Equal(t, uint64(1_000_000-2*21_000), res.pool)
	assert.Equal(t, uint64(2*21_000), res.used)
}

// payloadRan tells if a party, given gas as the limit of a private transaction with this payload, ran it: a call stores 1 in
// the slot 0 of agreeContract (in the private state), a creation leaves its code.
func payloadRan(t *testing.T, config *params.ChainConfig, payload []byte, creation bool, gas uint64) bool {
	t.Helper()
	party := boundNodes(payload)[0]
	setup := func(priv *state.StateDB) {
		priv.SetCode(agreeContract, common.FromHex("0x600160005500")) // PUSH1 1 PUSH1 0 SSTORE STOP
		priv.SetNonce(agreeContract, 1)
	}
	res := runBoundPayload(t, party, config, creation, gas, setup)
	if res.errs[0] != nil {
		return false // not even the gas of the hash
	}
	if creation {
		return len(res.private.GetCode(crypto.CreateAddress(agreeSender, 0))) > 0
	}
	return res.private.GetState(agreeContract, common.Hash{}) == common.BigToHash(common.Big1)
}

// minimumGas is the smallest gas limit with which the payload runs.
func minimumGas(t *testing.T, config *params.ChainConfig, payload []byte, creation bool) uint64 {
	t.Helper()
	const most = 1_900_000 // the block of runBoundPayload has 2M
	require.True(t, payloadRan(t, config, payload, creation, most), "it runs with a lot of gas")
	return uint64(sort.Search(most, func(gas int) bool { return payloadRan(t, config, payload, creation, uint64(gas)) }))
}

// A payload is paid as the data of a transaction is (#294): the gas it needs is that of the hash of the transaction, that of
// its bytes (16 for a byte which is not zero, 68 before Istanbul, 4 for a zero) and that of its words as an init code after
// Shanghai, and what it runs. With less the party gives it no gas, and every party does the same. The limit is found by search, so
// the test sees one gas more or less.
func TestAPrivatePayloadIsPaidAsData(t *testing.T) {
	// the init code returns the two bytes 0x602a as the code, and the rest of the payload is data it never runs
	smallCreate := common.FromHex("0x6002600c60003960026000f3602a")
	largeCreate := append(append([]byte{}, smallCreate...), make([]byte, 5_000)...)
	for i := len(smallCreate); i < len(largeCreate); i += 2 {
		largeCreate[i] = 0x5b // zero and non-zero bytes
	}
	smallCall := []byte{0x01}
	largeCall := make([]byte, 6_000)
	for i := range largeCall {
		if i%3 != 0 {
			largeCall[i] = byte(i)
		}
	}
	hash := common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475")

	// what the transaction has to pay, from the rules, written again here
	dataGas := func(config *params.ChainConfig, payload []byte, creation bool) uint64 {
		nonZero := params.TxDataNonZeroGasEIP2028
		if !config.IsIstanbul(big.NewInt(1)) {
			nonZero = params.TxDataNonZeroGasFrontier
		}
		var gas uint64
		for _, b := range payload {
			if b == 0 {
				gas += params.TxDataZeroGas
			} else {
				gas += nonZero
			}
		}
		if creation && config.IsEIP3860(big.NewInt(1), 1) {
			gas += 2 * ((uint64(len(payload)) + 31) / 32)
		}
		return gas
	}
	hashGas := func(config *params.ChainConfig, creation bool) uint64 {
		gas, err := IntrinsicGas(hash, nil, nil, creation, true, config.IsIstanbul(big.NewInt(1)), config.IsEIP3860(big.NewInt(1), 1))
		require.NoError(t, err)
		return gas
	}

	configs := map[string]func(*params.ChainConfig){
		"istanbul":        func(*params.ChainConfig) {},
		"before istanbul": func(c *params.ChainConfig) { c.IstanbulBlock, c.MuirGlacierBlock = nil, nil },
		"shanghai":        func(c *params.ChainConfig) { prague(c) },
	}
	for name, change := range configs {
		config := *params.SmiloTestChainConfig
		change(&config)
		t.Run(name+", a call", func(t *testing.T) {
			// PUSH1, PUSH1 and the SSTORE of a slot which was zero (and cold, after Berlin)
			need := uint64(3 + 3 + 20_000)
			if config.IsBerlin(big.NewInt(1)) {
				need += 2_100
			}
			small, large := minimumGas(t, &config, smallCall, false), minimumGas(t, &config, largeCall, false)
			assert.Equal(t, hashGas(&config, false)+dataGas(&config, smallCall, false)+need, small, "the small payload")
			assert.Equal(t, hashGas(&config, false)+dataGas(&config, largeCall, false)+need, large, "the large payload")
		})
		t.Run(name+", a creation", func(t *testing.T) {
			small, large := minimumGas(t, &config, smallCreate, true), minimumGas(t, &config, largeCreate, true)
			assert.Equal(t, dataGas(&config, largeCreate, true)-dataGas(&config, smallCreate, true), large-small,
				"the large payload needs the gas of its bytes more than the small one")
			// what the init code needs is the same for both, and it is what the small one has left
			run := small - hashGas(&config, true) - dataGas(&config, smallCreate, true)
			assert.Less(t, run, uint64(3_000), "what the init code runs")
			assert.Equal(t, run, large-hashGas(&config, true)-dataGas(&config, largeCreate, true))
		})
		t.Run(name+", the four kinds of node agree", func(t *testing.T) {
			for _, c := range []struct {
				payload  []byte
				creation bool
			}{{largeCall, false}, {largeCreate, true}} {
				// on both sides of the limit at which the payload runs
				min := minimumGas(t, &config, c.payload, c.creation)
				for _, gas := range []uint64{min - 1, min} {
					var first *boundResult
					for _, n := range boundNodes(c.payload) {
						res := runBoundPayload(t, n, &config, c.creation, gas, func(priv *state.StateDB) {
							priv.SetCode(agreeContract, common.FromHex("0x600160005500"))
							priv.SetNonce(agreeContract, 1)
						})
						require.NoError(t, res.errs[0], n.name)
						assert.Equal(t, uint64(2_000_000)-gas, res.pool, "the pool of %s", n.name)
						assert.Equal(t, uint64(0), res.used, n.name)
						if first == nil {
							first = &res
						} else {
							assert.Equal(t, first.public.IntermediateRoot(true), res.public.IntermediateRoot(true), "the public state of %s", n.name)
						}
					}
				}
			}
		})
	}
}

// What a payload has when its bytes cost more than the gas limit leaves: no gas. A call to an account which has no code is not
// hurt by it, and a call to code or a creation runs out of gas on the first operation, on every party.
func TestAPayloadWithNoGasLeftDoesNothing(t *testing.T) {
	config := *params.SmiloTestChainConfig
	payload := make([]byte, 1000)
	for i := range payload {
		payload[i] = 0xff
	}
	hash := common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475")
	hashGas, err := IntrinsicGas(hash, nil, nil, false, true, true, false)
	require.NoError(t, err)
	// the limit pays for the hash and for 999 of the bytes
	res := runBoundPayload(t, boundNodes(payload)[0], &config, false, hashGas+999*params.TxDataNonZeroGasEIP2028, func(priv *state.StateDB) {
		priv.SetCode(agreeContract, common.FromHex("0x600160005500"))
		priv.SetNonce(agreeContract, 1)
	})
	require.NoError(t, res.errs[0])
	assert.Equal(t, common.Hash{}, res.private.GetState(agreeContract, common.Hash{}), "the code did not run")
	// and the transaction is valid, took the whole limit from the block, and has its nonce used
	assert.Equal(t, uint64(1), res.public.GetNonce(agreeSender))
}

func hexutilBytes(b []byte) string { return "0x" + common.Bytes2Hex(b) }

// runBoundPayload is one private transaction of a block of 2M, a call of agreeContract or a creation, with the gas limit gas.
// setup fills the private state of a party.
func runBoundPayload(t *testing.T, n boundNode, config *params.ChainConfig, creation bool, gas uint64, setup func(*state.StateDB)) boundResult {
	t.Helper()
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = n.vault

	public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	privateState, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)
	if n.party && setup != nil {
		setup(privateState)
	}
	public.IntermediateRoot(false)
	privateState.IntermediateRoot(false)

	cfg := *config
	header := &types.Header{Number: big.NewInt(1), Time: 1, Difficulty: big.NewInt(1), GasLimit: 2_000_000, BaseFee: big.NewInt(0)}
	pool := new(GasPool).AddGas(2_000_000)
	coinbase := agreeCoinbase
	used := new(uint64)
	hash := common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475")
	var tx *types.Transaction
	if creation {
		tx = types.NewContractCreation(0, new(big.Int), gas, new(big.Int), hash)
	} else {
		tx = types.NewTransaction(0, agreeContract, new(big.Int), gas, new(big.Int), hash)
	}
	tx.SetPrivate()
	tx = signAgree(t, tx, types.QuorumPrivateTxSigner{}, agreeKey)
	_, _, err = ApplyTransaction(&cfg, nil, &coinbase, pool, public, privateState, header, tx, used, vm.Config{})
	return boundResult{errs: []error{err}, pool: pool.Gas(), used: *used, private: privateState, public: public}
}

// A node refuses a block whose private transactions have gas limits which together are above its gas limit: the old
// rule made such blocks, and a chain with a block of the kind does not replay (#294). The block is made with a pool
// which holds more than the block, as a node of the old release had.
func TestABlockWithMorePrivateGasThanItHasIsRefused(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = nil // no node has a payload to run: the blocks of the test have the same roots on both sides

	for _, c := range []struct {
		name    string
		percent []uint64 // the gas limit of each private transaction, as a part of the block's
		refused bool
	}{
		{name: "50% and 50%", percent: []uint64{50, 50}},
		{name: "60% and 60%", percent: []uint64{60, 60}, refused: true},
		{name: "100%, 100% and 100%", percent: []uint64{100, 100, 100}, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			config := *params.SmiloTestChainConfig
			gspec := &Genesis{
				Config: &config, GasLimit: 4_000_000, Difficulty: big.NewInt(1), BaseFee: big.NewInt(0),
				Alloc: GenesisAlloc{agreeSender: {Balance: big.NewInt(params.Ether)}},
			}
			engine := ethash.NewFaker()
			gendb := rawdb.NewMemoryDatabase()
			genesis := gspec.MustCommit(gendb, triedb.NewDatabase(gendb, triedb.HashDefaults))
			blocks, _ := GenerateChain(&config, genesis, engine, gendb, 1, func(i int, b *BlockGen) {
				b.SetCoinbase(agreeCoinbase)
				limit := b.header.GasLimit
				// a pool of the old release: the limits of the private transactions come back
				b.gasPool.AddGas(limit * 4)
				for nonce, percent := range c.percent {
					tx := types.NewTransaction(uint64(nonce), agreeContract, new(big.Int), limit*percent/100, new(big.Int), common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475"))
					tx.SetPrivate()
					b.AddTx(signAgree(t, tx, types.QuorumPrivateTxSigner{}, agreeKey))
				}
			})
			require.Len(t, blocks, 1)

			db := rawdb.NewMemoryDatabase()
			gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
			chain, err := NewBlockChain(db, nil, &config, engine, vm.Config{}, nil, nil, nil, nil)
			require.NoError(t, err)
			defer chain.Stop()
			// the prefetcher runs the transactions on its own pool, and stops where the block does: it does not run what
			// no node will take
			pre, vaultPre, err := chain.StateAt(chain.Genesis().Root())
			require.NoError(t, err)
			newStatePrefetcher(&config, chain, engine).Prefetch(blocks[0], pre, vaultPre, vm.Config{}, nil)
			taken := uint64(len(c.percent))
			if c.refused {
				taken = 1
				for sum, i := c.percent[0], 1; i < len(c.percent) && sum+c.percent[i] <= 100; i++ {
					sum += c.percent[i]
					taken++
				}
			}
			assert.Equal(t, taken, pre.GetNonce(agreeSender), "the transactions the prefetcher ran")

			_, err = chain.InsertChain(blocks)
			if c.refused {
				require.Error(t, err)
				assert.Contains(t, err.Error(), ErrGasLimitReached.Error())
				assert.Equal(t, uint64(0), chain.CurrentBlock().Number.Uint64(), "the block is not the head")
			} else {
				require.NoError(t, err)
				assert.Equal(t, uint64(1), chain.CurrentBlock().Number.Uint64())
			}
		})
	}
}

// A call has a pool of the largest size: what the block keeps of it does not overflow.
func TestAPrivateCallInAPoolOfTheLargestSize(t *testing.T) {
	for _, n := range boundNodes(common.FromHex("0x01")) {
		res := runBound(t, n, ^uint64(0), nil, nil, []boundTx{{true, 5_000_000}})
		require.Len(t, res.errs, 1, n.name)
		require.NoError(t, res.errs[0], n.name)
		assert.Equal(t, ^uint64(0)-5_000_000, res.pool, n.name)
	}
}
