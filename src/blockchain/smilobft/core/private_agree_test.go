package core

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
)

// The nodes of a network are not alike for a private transaction: one is a party and runs its
// payload, one is not a party, the vault of one does not answer and one has none. All of them have
// to agree on the block: on whether the transaction is valid, on the gas it takes from the block and
// on the public state (#291).

var (
	agreeKey, _   = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	agreeSender   = crypto.PubkeyToAddress(agreeKey.PublicKey)
	agreeContract = common.HexToAddress("0xc0de000000000000000000000000000000000291")
	agreeTarget   = common.HexToAddress("0x1111111111111111111111111111111111111111")
	agreeCoinbase = common.HexToAddress("0xc01bba5e00000000000000000000000000000000")
)

const (
	agreeGas  = uint64(200_000)
	agreePool = uint64(1_000_000)
)

// sendCoin calls agreeTarget with 1000 wei.
func sendCoin() []byte {
	code := common.FromHex("0x6000600060006000" + "6103e8" + "73")
	code = append(code, agreeTarget.Bytes()...)
	return append(code, common.FromHex("0x5af100")...)
}

// staticCall makes a static call to agreeTarget.
func staticCall() []byte {
	code := common.FromHex("0x6000600060006000" + "73")
	code = append(code, agreeTarget.Bytes()...)
	return append(code, common.FromHex("0x5afa00")...)
}

type agreeCase struct {
	name string
	to   *common.Address
	// payload is what the vault of a party answers
	payload []byte
	value   int64
	gas     uint64
	// setup fills the public state of every node and the private state of a party
	setup func(public, private *state.StateDB)
	// refused: no block may carry the transaction, for this reason
	refused error
	// config changes the chain of the test, which is SmiloTestChainConfig
	config func(*params.ChainConfig)
	// baseFee of the block, for a chain with London
	baseFee int64
}

// agreeResult is what the header of a block commits to.
type agreeResult struct {
	err        string
	root       common.Hash
	gas        uint64
	used       uint64
	status     uint64
	cumulative uint64
	receiptGas uint64
	bloom      types.Bloom
}

func applyOn(t *testing.T, c agreeCase, vault private.BlackboxVault, party bool) (agreeResult, *state.StateDB) {
	t.Helper()
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = vault

	public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	privateState, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)
	if c.setup != nil {
		other := privateState
		if !party {
			other = nil
		}
		c.setup(public, other)
	}
	public.IntermediateRoot(false)
	privateState.IntermediateRoot(false)

	gas := c.gas
	if gas == 0 {
		gas = agreeGas
	}
	data := common.FromHex("0x4ab80888354582b92ab442a317828386e4bf21ea4a38d1a9183fbb715f199475")
	var tx *types.Transaction
	if c.to == nil {
		tx = types.NewContractCreation(0, big.NewInt(c.value), gas, new(big.Int), data)
	} else {
		tx = types.NewTransaction(0, *c.to, big.NewInt(c.value), gas, new(big.Int), data)
	}
	tx.SetPrivate()
	header := &types.Header{Number: big.NewInt(1), Time: 1, Difficulty: big.NewInt(1), GasLimit: agreePool, BaseFee: big.NewInt(c.baseFee)}
	config := *params.SmiloTestChainConfig
	if c.config != nil {
		c.config(&config)
	}
	tx = signAgree(t, tx, types.QuorumPrivateTxSigner{}, agreeKey)
	from, err := types.Sender(types.MakeSigner(&config, header.Number, header.Time), tx)
	require.NoError(t, err)
	require.Equal(t, agreeSender, from, "the node has to recover the funded sender")

	pool := new(GasPool).AddGas(agreePool)
	coinbase := agreeCoinbase
	used := new(uint64)
	receipt, _, err := ApplyTransaction(&config, nil, &coinbase, pool, public, privateState, header, tx, used, vm.Config{})
	if err != nil {
		return agreeResult{err: err.Error()}, public
	}
	return agreeResult{
		root: public.IntermediateRoot(true), gas: pool.Gas(), used: *used,
		status: receipt.Status, cumulative: receipt.CumulativeGasUsed, receiptGas: receipt.GasUsed, bloom: receipt.Bloom,
	}, public
}

func signAgree(t *testing.T, tx *types.Transaction, signer types.Signer, key *ecdsa.PrivateKey) *types.Transaction {
	t.Helper()
	signed, err := types.SignTx(tx, signer, key)
	require.NoError(t, err)
	require.True(t, signed.IsPrivate())
	return signed
}

func TestPrivateTransactionSameOnEveryNode(t *testing.T) {
	code := func(at common.Address, code []byte) func(public, private *state.StateDB) {
		return func(public, _ *state.StateDB) {
			public.SetCode(at, code)
			public.SetBalance(at, uint256.NewInt(10_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
		}
	}
	refunds := func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = true, true }
	cases := []agreeCase{
		{name: "call", to: &agreeContract, payload: common.FromHex("0x01")},
		{name: "contract creation", payload: common.FromHex("0x600a600c600039600a6000f3602a60005260206000f3")},
		{name: "public contract stores", to: &agreeContract, payload: common.FromHex("0x01"), setup: code(agreeContract, common.FromHex("0x600160005500"))},
		{name: "public contract logs", to: &agreeContract, payload: common.FromHex("0x01"), setup: code(agreeContract, common.FromHex("0x60006000a000"))},
		{name: "public contract sends coin", to: &agreeContract, payload: common.FromHex("0x01"), setup: code(agreeContract, sendCoin())},
		{name: "private contract sends the coin of its public account", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: func(public, private *state.StateDB) {
				public.SetBalance(agreeContract, uint256.NewInt(10_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
				public.SetBalance(agreeTarget, uint256.NewInt(1), big.NewInt(0), tracing.BalanceChangeUnspecified)
				if private != nil {
					private.SetCode(agreeContract, sendCoin())
					private.SetNonce(agreeContract, 1)
				}
			}},
		{name: "public contract makes a static call to an empty account", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: func(public, _ *state.StateDB) {
				public.SetCode(agreeContract, staticCall())
				public.CreateAccount(agreeTarget)
			}},
		// the revert of the public state does not undo a touch of the account 0x03
		{name: "public contract makes a static call to an empty account 0x03", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: func(public, _ *state.StateDB) {
				public.SetCode(agreeContract, common.FromHex("0x60006000600060006003"+"5afa00"))
				public.CreateAccount(common.BytesToAddress([]byte{3}))
			}},
		// the refunds of a private account which a public contract calls statically go to the public state
		{name: "public contract calls a private one which destroys itself", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: func(public, private *state.StateDB) {
				public.SetCode(agreeContract, staticCall())
				public.SetNonce(agreeContract, 1)
				if private != nil {
					private.SetCode(agreeTarget, common.FromHex("0x600aff"))
					private.SetNonce(agreeTarget, 1)
				}
			}},
		{name: "private contract makes a static call to an empty account", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: func(public, private *state.StateDB) {
				public.CreateAccount(agreeTarget)
				if private != nil {
					private.SetCode(agreeContract, staticCall())
					private.SetNonce(agreeContract, 1)
				}
			}},
		// an empty block producer account is deleted by the fee of nothing
		{name: "reverting creation, empty coinbase", payload: common.FromHex("0x60006000fd"), config: refunds,
			setup: func(public, _ *state.StateDB) { public.CreateAccount(agreeCoinbase) }},
		{name: "call, empty coinbase, no gas refunded", to: &agreeContract, payload: common.FromHex("0x01"),
			config: func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = true, false },
			setup:  func(public, _ *state.StateDB) { public.CreateAccount(agreeCoinbase) }},
		{name: "reverting call, empty coinbase", to: &agreeContract, payload: common.FromHex("0x01"), config: refunds,
			setup: func(public, private *state.StateDB) {
				public.CreateAccount(agreeCoinbase)
				if private != nil {
					private.SetCode(agreeContract, common.FromHex("0x60006000fd"))
					private.SetNonce(agreeContract, 1)
				}
			}},
		{name: "contract creation, gas refunded", payload: common.FromHex("0x600a600c600039600a6000f3602a60005260206000f3"), config: refunds},
		{name: "contract creation, no gas", payload: common.FromHex("0x00"),
			config: func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = false, false }},
		{name: "public contract sends coin, Cancun and Prague", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: code(agreeContract, sendCoin()), config: prague},
		// no gas price is below any base fee (#290)
		{name: "public contract sends coin, base fee", to: &agreeContract, payload: common.FromHex("0x01"),
			setup: code(agreeContract, sendCoin()), config: prague, baseFee: params.InitialBaseFee},
		{name: "value", to: &agreeContract, payload: common.FromHex("0x01"), value: 1000, refused: ErrPrivateValue},
		{name: "value of a contract creation", payload: common.FromHex("0x00"), value: 1000, refused: ErrPrivateValue},
		{name: "gas below the intrinsic gas", to: &agreeContract, payload: common.FromHex("0x01"), gas: 21_000, refused: ErrIntrinsicGas},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			notParty, _ := applyOn(t, c, &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {[]byte{}, nil}}}, false)
			party, _ := applyOn(t, c, &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {c.payload, nil}}}, true)
			failing, _ := applyOn(t, c, &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {nil, errors.New("vault is down")}}}, false)
			none, _ := applyOn(t, c, nil, false)

			assert.Equal(t, notParty, party, "party")
			assert.Equal(t, notParty, failing, "vault which fails")
			assert.Equal(t, notParty, none, "no vault")
			if c.refused != nil {
				assert.Contains(t, notParty.err, c.refused.Error(), "a block with this transaction is not valid")
			} else {
				assert.Empty(t, notParty.err)
				// the block keeps the whole gas limit of the transaction, and its receipt has no gas (#294)
				gas := c.gas
				if gas == 0 {
					gas = agreeGas
				}
				assert.Equal(t, agreePool-gas, notParty.gas, "what is left of the pool")
				assert.Equal(t, uint64(0), notParty.used, "gas used of the block")
			}
		})
	}
}

// prague adds the forks up to Prague to the chain of a test.
func prague(c *params.ChainConfig) {
	zero := uint64(0)
	c.BerlinBlock, c.LondonBlock = big.NewInt(0), big.NewInt(0)
	c.ShanghaiTime, c.CancunTime, c.PragueTime = &zero, &zero, &zero
}

// The private state is one for the whole block, and a node only runs the transactions it is a party
// of: what one transaction leaves behind for the next one has to be nothing, or two parties of the
// same transaction get different results (transient storage, EIP-1153, and the warm accounts and
// slots of EIP-2929).
func TestPrivateStateIsTheSameForEveryParty(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {[]byte{1}, nil}}}

	config := *params.SmiloTestChainConfig
	prague(&config)
	// slot 1 gets what is in transient slot 0, slot 2 the gas which a read of slot 3 took, then
	// transient slot 0 is set
	code := common.FromHex("0x60005c600155" + "5a600354505a900360025560" + "0760005d00")

	run := func(transactions int) (common.Hash, common.Hash) {
		public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		privateState, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)
		privateState.SetCode(agreeContract, code)
		privateState.SetNonce(agreeContract, 1)

		header := &types.Header{Number: big.NewInt(1), Time: 1, Difficulty: big.NewInt(1), GasLimit: agreePool, BaseFee: new(big.Int)}
		pool := new(GasPool).AddGas(agreePool)
		for nonce := 0; nonce < transactions; nonce++ {
			tx := types.NewTransaction(uint64(nonce), agreeContract, new(big.Int), agreeGas, new(big.Int), []byte{1, 2, 3})
			tx.SetPrivate()
			tx = signAgree(t, tx, types.QuorumPrivateTxSigner{}, agreeKey)
			_, receipt, err := ApplyTransaction(&config, nil, &agreeCoinbase, pool, public, privateState, header, tx, new(uint64), vm.Config{})
			require.NoError(t, err)
			require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
		}
		slot := func(i byte) common.Hash { return privateState.GetState(agreeContract, common.Hash{31: i}) }
		return slot(1), slot(2)
	}
	transientAlone, gasAlone := run(1)
	transientAfter, gasAfter := run(2)
	assert.Equal(t, transientAlone, transientAfter, "transient storage of an earlier transaction")
	assert.Equal(t, gasAlone, gasAfter, "gas of a read which an earlier transaction made warm")
}

// A private contract which pays a public account is told that the payment failed: its own state must not
// record coin which did not move.
func TestPrivateContractCannotPayThePublicState(t *testing.T) {
	// slot 1 gets 1 plus what the CALL with 1000 wei to agreeTarget gave
	code := common.FromHex("0x6000600060006000" + "6103e8" + "73")
	code = append(code, agreeTarget.Bytes()...)
	code = append(code, common.FromHex("0x5af1"+"600101"+"600155"+"00")...)
	var privateState *state.StateDB
	c := agreeCase{name: "pay", to: &agreeContract, payload: []byte{1}, setup: func(public, private *state.StateDB) {
		public.SetBalance(agreeContract, uint256.NewInt(10_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
		public.SetBalance(agreeTarget, uint256.NewInt(1), big.NewInt(0), tracing.BalanceChangeUnspecified)
		private.SetCode(agreeContract, code)
		private.SetNonce(agreeContract, 1)
		privateState = private
	}}
	result, public := applyOn(t, c, &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {c.payload, nil}}}, true)
	require.Empty(t, result.err)
	assert.Equal(t, common.Hash{31: 1}, privateState.GetState(agreeContract, common.Hash{31: 1}), "the CALL failed")
	assert.Equal(t, uint64(1), public.GetBalance(agreeTarget).Uint64())
}

// The prefetcher runs a public transaction as block processing does, with one state: it was given the
// private state too, so the execution was taken for a private one and could not write.
func TestPrefetchOfAPublicTransactionWrites(t *testing.T) {
	config := params.SmiloTestChainConfig
	public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	privateState, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)
	public.SetCode(agreeContract, common.FromHex("0x600160005500"))

	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), GasLimit: agreePool}
	signer := types.MakeSigner(config, header.Number, header.Time)
	tx, err := types.SignTx(types.NewTransaction(0, agreeContract, new(big.Int), agreeGas, new(big.Int), nil), signer, agreeKey)
	require.NoError(t, err)

	require.NoError(t, precacheTransaction(config, &noChain{config: config}, &agreeCoinbase, new(GasPool).AddGas(agreePool), public, privateState, header, tx, nil, vm.Config{}))
	assert.Equal(t, common.Hash{31: 1}, public.GetState(agreeContract, common.Hash{}), "the slot which the transaction writes")
}
