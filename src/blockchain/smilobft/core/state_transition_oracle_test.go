package core

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130/bindings"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

// What a transaction paid for its gas, once it is applied on a Tendermint chain.
type oracleTxResult struct {
	failed       bool
	gasUsed      uint64
	senderPaid   *big.Int // coin
	smiloPayUsed *big.Int
	contractGot  *big.Int // what the Autonity contract was credited
}

func applyOnTendermint(t *testing.T, to *common.Address, data []byte, code map[common.Address][]byte) oracleTxResult {
	config := *params.TestChainConfig
	config.Ethash = nil
	config.AutonityContractConfig = &params.AutonityContractGenesis{}
	config.Tendermint = &params.TendermintConfig{}

	var (
		sender     = common.HexToAddress("0x1111")
		balance    = new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil)
		gasPrice   = big.NewInt(1000)
		statedb, _ = state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	)
	statedb.AddBalance(sender, uint256.MustFromBig(balance), big.NewInt(0), tracing.BalanceChangeUnspecified)
	smiloPay := statedb.GetSmiloPay(sender, big.NewInt(100))
	for address, c := range code {
		statedb.SetCode(address, c)
	}
	msg := newTestMessage(sender, to, 0, new(big.Int), 200000, gasPrice, gasPrice, gasPrice, data, nil, true)
	header := &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	author := common.HexToAddress("0x3333")
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &author), NewEVMTxContext(msg), statedb, statedb, &config, vm.Config{})
	result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.NoError(t, err)
	return oracleTxResult{
		failed:       result.Failed(),
		gasUsed:      result.UsedGas,
		senderPaid:   new(big.Int).Sub(balance, statedb.GetBalance(sender).ToBig()),
		smiloPayUsed: new(big.Int).Sub(smiloPay, statedb.GetSmiloPay(sender, big.NewInt(100))),
		contractGot:  statedb.GetBalance(params.AutonityContractAddress).ToBig(),
	}
}

// A successful vote of a validator to the oracle contract is free (the voters are refunded what the vote cost, in coin
// and in SmiloPay), a call of anything else is not, and a contract creation never is.
func TestOracleVoteIsFree(t *testing.T) {
	oracle := params.OracleContractAddress
	other := common.HexToAddress("0x2222")
	// the code of the oracle contract does not matter here: it succeeds
	stop := []byte{0x00}
	vote, err := generated.OracleAbi.Pack("vote", big.NewInt(1), []bindings.IOracleReport{}, big.NewInt(0), uint8(0))
	require.NoError(t, err)
	notVote, err := generated.OracleAbi.Pack("getVoters")
	require.NoError(t, err)

	t.Run("a vote is free", func(t *testing.T) {
		r := applyOnTendermint(t, &oracle, vote, map[common.Address][]byte{oracle: stop})
		require.False(t, r.failed)
		require.True(t, r.gasUsed > 21000)
		require.Zero(t, r.senderPaid.Sign(), "the sender paid %v", r.senderPaid)
		require.Zero(t, r.smiloPayUsed.Sign(), "the vote used %v of SmiloPay", r.smiloPayUsed)
		require.Zero(t, r.contractGot.Sign(), "the Autonity contract got %v", r.contractGot)
	})
	t.Run("another function of the oracle is not", func(t *testing.T) {
		r := applyOnTendermint(t, &oracle, notVote, map[common.Address][]byte{oracle: stop})
		require.False(t, r.failed)
		require.True(t, r.senderPaid.Sign() > 0)
		require.Equal(t, r.senderPaid, r.contractGot)
	})
	t.Run("the vote selector sent to another contract is not", func(t *testing.T) {
		r := applyOnTendermint(t, &other, vote, map[common.Address][]byte{other: stop})
		require.False(t, r.failed)
		require.True(t, r.senderPaid.Sign() > 0)
		require.Equal(t, r.senderPaid, r.contractGot)
	})
	t.Run("a failed vote is not", func(t *testing.T) {
		revert := []byte{0x60, 0x00, 0x60, 0x00, 0xfd} // PUSH1 0 PUSH1 0 REVERT
		r := applyOnTendermint(t, &oracle, vote, map[common.Address][]byte{oracle: revert})
		require.True(t, r.failed)
		require.True(t, r.senderPaid.Sign() > 0)
	})
	t.Run("a contract creation which has the data of a vote is not", func(t *testing.T) {
		// upstream skips the check of the recipient when there is none, so that a creation whose code starts with the
		// selector of the vote counts as a vote and is refunded (a creation with such a code has to run: the first
		// bytes are the selector, which are no opcodes which succeed, so the function is tested itself)
		sender := common.HexToAddress("0x1111")
		gasPrice := big.NewInt(1000)
		creation := newTestMessage(sender, nil, 0, new(big.Int), 200000, gasPrice, gasPrice, gasPrice, vote, nil, true)
		require.False(t, isReimbursable(creation))
		call := newTestMessage(sender, &oracle, 0, new(big.Int), 200000, gasPrice, gasPrice, gasPrice, vote, nil, true)
		require.True(t, isReimbursable(call))
	})
}

// The reports of a fault to the accountability contract are free like the votes (Autonity 1.1.1: the validators which
// report a fault are not paid for the transaction by the contract, so they are reimbursed): the three functions which
// submit an accusation, a misbehaviour or a proof of innocence. Anything else of the contract is not free.
func TestAccountabilityReportIsFree(t *testing.T) {
	accountability := params.AccountabilityContractAddress
	stop := []byte{0x00}
	event := bindings.IAccountabilityEvent{
		Reporter: common.HexToAddress("0x1111"), Offender: common.HexToAddress("0x2222"), RawProof: []byte{1},
		Id: big.NewInt(0), Block: big.NewInt(0), Epoch: big.NewInt(0), ReportingBlock: big.NewInt(0), MessageHash: big.NewInt(0),
	}
	for _, name := range []string{"handleMisbehaviour", "handleAccusation", "handleInnocenceProof"} {
		data, err := generated.AccountabilityAbi.Pack(name, event)
		require.NoError(t, err, name)
		r := applyOnTendermint(t, &accountability, data, map[common.Address][]byte{accountability: stop})
		require.False(t, r.failed, name)
		require.True(t, r.gasUsed > 21000, name)
		require.Zero(t, r.senderPaid.Sign(), "%s: the sender paid %v", name, r.senderPaid)
		require.Zero(t, r.contractGot.Sign(), "%s: the Autonity contract got %v", name, r.contractGot)
	}

	t.Run("another function of the accountability contract is not", func(t *testing.T) {
		data, err := generated.AccountabilityAbi.Pack("getEvent", big.NewInt(0))
		require.NoError(t, err)
		r := applyOnTendermint(t, &accountability, data, map[common.Address][]byte{accountability: stop})
		require.False(t, r.failed)
		require.True(t, r.senderPaid.Sign() > 0)
		require.Equal(t, r.senderPaid, r.contractGot)
	})
	t.Run("the selector sent to another contract is not", func(t *testing.T) {
		other := common.HexToAddress("0x2222")
		data, err := generated.AccountabilityAbi.Pack("handleMisbehaviour", event)
		require.NoError(t, err)
		r := applyOnTendermint(t, &other, data, map[common.Address][]byte{other: stop})
		require.False(t, r.failed)
		require.True(t, r.senderPaid.Sign() > 0)
	})
}
