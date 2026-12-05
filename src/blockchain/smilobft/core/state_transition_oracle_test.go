package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0120"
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
	statedb.AddBalance(sender, balance, big.NewInt(0))
	smiloPay := statedb.GetSmiloPay(sender, big.NewInt(100))
	for address, c := range code {
		statedb.SetCode(address, c)
	}
	msg := types.NewMessage(sender, to, 0, new(big.Int), 200000, gasPrice, gasPrice, gasPrice, data, nil, true)
	header := &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	author := common.HexToAddress("0x3333")
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &author), NewEVMTxContext(msg), statedb, statedb, &config, vm.Config{})
	result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.NoError(t, err)
	return oracleTxResult{
		failed:       result.Failed(),
		gasUsed:      result.UsedGas,
		senderPaid:   new(big.Int).Sub(balance, statedb.GetBalance(sender)),
		smiloPayUsed: new(big.Int).Sub(smiloPay, statedb.GetSmiloPay(sender, big.NewInt(100))),
		contractGot:  statedb.GetBalance(autonity_tendermint_0120.AutonityContractAddress),
	}
}

// A successful vote of a validator to the oracle contract is free (the voters are refunded what the vote cost, in coin
// and in SmiloPay), a call of anything else is not, and a contract creation never is.
func TestOracleVoteIsFree(t *testing.T) {
	oracle := autonity_tendermint_0120.OracleContractAddress
	other := common.HexToAddress("0x2222")
	// the code of the oracle contract does not matter here: it succeeds
	stop := []byte{0x00}
	vote, err := generated.OracleAbi.Pack("vote", big.NewInt(1), []*big.Int{}, big.NewInt(0))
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
	t.Run("a contract creation which starts with the selector of the vote is not", func(t *testing.T) {
		// ADDRESS PUSH30 <selector tail and 28 bytes> PUSH1 0 PUSH1 0 RETURN: the first four bytes are the selector of vote
		// (0x30 is ADDRESS and 0x7d is PUSH30, which takes the next 30 bytes), the code succeeds and deploys nothing
		initCode := append(append([]byte{}, vote[:4]...), make([]byte, 28)...)
		initCode = append(initCode, 0x60, 0x00, 0x60, 0x00, 0xf3)
		require.Equal(t, vote[:4], initCode[:4])
		r := applyOnTendermint(t, nil, initCode, nil)
		require.False(t, r.failed, "the creation has to succeed to show the refund of upstream")
		require.True(t, r.senderPaid.Sign() > 0, "the creation was free")
		require.Equal(t, r.senderPaid, r.contractGot)
	})
}
