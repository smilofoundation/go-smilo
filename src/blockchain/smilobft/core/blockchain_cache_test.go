package core

import (
	"os"
	"encoding/binary"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

var ethHashConfig = &types.ContractsConfig{
	EpochPeriod: new(big.Int).SetUint64(params.TestTendermintChainConfig.AutonityContractConfig.EpochPeriod),
	BlockPeriod: new(big.Int).SetUint64(params.TestTendermintChainConfig.AutonityContractConfig.BlockPeriod),
	GasLimit:    new(big.Int).SetUint64(params.TestTendermintChainConfig.AutonityContractConfig.GasLimit),

	ClusteringThreshold: new(big.Int).SetUint64(params.TestTendermintChainConfig.AutonityContractConfig.ClusteringThreshold),
	Accountability: types.AccountabilityParams{
		Range:       new(big.Int).SetUint64(params.TestTendermintChainConfig.AccountabilityConfig.Range),
		Delta:       new(big.Int).SetUint64(params.TestTendermintChainConfig.AccountabilityConfig.Delta),
		GracePeriod: new(big.Int),
	},
	Eip1559: types.Eip1559Params{
		MinBaseFee:               new(big.Int).SetUint64(params.TestMinBaseFee),
		BaseFeeChangeDenominator: new(big.Int).SetUint64(params.DefaultBaseFeeChangeDenominator),
		ElasticityMultiplier:     new(big.Int).SetUint64(params.DefaultElasticityMultiplier),
		GasLimitBoundDivisor:     new(big.Int).SetUint64(params.DefaultGasLimitBoundDivisor),
	},
}

// helper function to arbitrarly assign slots in cache
func tamperCache(t *testing.T, db ethdb.Database, number uint64, tamperedData []byte) {
	enc := make([]byte, 8)
	binary.BigEndian.PutUint64(enc, number)

	contractsConfigPrefix := []byte("CC")
	err := db.Put(append(contractsConfigPrefix, enc...), tamperedData)
	require.NoError(t, err)
}

func TestBlockchainCache(t *testing.T) {
	log.SetDefault(log.NewLogger(log.NewTerminalHandler(os.Stderr, false)))

	blockToBeMined := 100
	targetBlock := uint64(blockToBeMined / 2)

	db, chain, err := newCanonical(ethash.NewFaker(), blockToBeMined, true)
	require.NoError(t, err)
	// an ethash chain has no engine which gives the contracts config of a block: the blocks get the config of the test
	for i := 0; i <= blockToBeMined; i++ {
		rawdb.WriteContractsConfig(db, uint64(i), ethHashConfig)
	}

	// all block should store the fake ethhash config
	eip1559Params, err := chain.Eip1559ParamsByHeight(targetBlock)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Eip1559.MinBaseFee.String(), eip1559Params.MinBaseFee.String())

	epochPeriod, err := chain.EpochPeriodByHeight(targetBlock + 1)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.EpochPeriod.String(), epochPeriod.String())

	accountabilityParams, err := chain.AccountabilityParamsByHeight(targetBlock - 1)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Accountability.Delta.String(), accountabilityParams.Delta.String())

	accountabilityParams, err = chain.AccountabilityParamsByHeight(targetBlock - 10)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Accountability.Range.String(), accountabilityParams.Range.String())

	accountabilityParams, err = chain.AccountabilityParamsByHeight(targetBlock + 10)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Accountability.GracePeriod.String(), accountabilityParams.GracePeriod.String())

	eip1559Params, err = chain.Eip1559ParamsByHeight(targetBlock)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Eip1559.BaseFeeChangeDenominator.String(), eip1559Params.BaseFeeChangeDenominator.String())

	eip1559Params, err = chain.Eip1559ParamsByHeight(targetBlock + 20)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Eip1559.ElasticityMultiplier.String(), eip1559Params.ElasticityMultiplier.String())

	gasLimit, err := chain.GasLimitByHeight(targetBlock + 30)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.GasLimit.String(), gasLimit.String())

	eip1559Params, err = chain.Eip1559ParamsByHeight(0)
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.Eip1559.GasLimitBoundDivisor.String(), eip1559Params.GasLimitBoundDivisor.String())

	// A chain which has no protocol contracts (this one is an ethash chain) cannot restore a config from its state:
	// a slot which is lost is an error, not a panic. (The restore from the state of the contract is tested with the
	// contracts, and by the live Tendermint networks.)
	t.Logf("tampering %d slot", targetBlock-1)
	tamperCache(t, db, targetBlock-1, []byte{})
	chain.contractsConfigCache.Purge()

	_, err = chain.Eip1559ParamsByHeight(targetBlock)
	require.Error(t, err)

	config, err := chain.readContractsConfigAt(targetBlock)
	require.NoError(t, err, "the slot of this block is not tampered")
	require.Equal(t, ethHashConfig.Eip1559.MinBaseFee.String(), config.Eip1559.MinBaseFee.String())
	require.Equal(t, ethHashConfig.EpochPeriod.String(), config.EpochPeriod.String())
	require.Equal(t, ethHashConfig.Accountability.Delta.String(), config.Accountability.Delta.String())
	require.Equal(t, ethHashConfig.Accountability.Range.String(), config.Accountability.Range.String())
	require.Equal(t, ethHashConfig.GasLimit.String(), config.GasLimit.String())
	require.Equal(t, ethHashConfig.Eip1559.GasLimitBoundDivisor.String(), config.Eip1559.GasLimitBoundDivisor.String())

	_, err = chain.restoreContractsConfigAt(targetBlock)
	require.Error(t, err)

	// trying to fetch config in the future fails
	t.Logf("trying to fetch at %d", targetBlock+1000)
	eip1559Params, err = chain.Eip1559ParamsByHeight(targetBlock + 1000)
	require.Error(t, err)
	t.Log(err)
	require.Nil(t, eip1559Params)

	// fetching for pending block is fine
	t.Logf("fetching at %d", blockToBeMined+1)
	gasLimit, err = chain.GasLimitByHeight(uint64(blockToBeMined + 1))
	require.NoError(t, err)
	require.Equal(t, ethHashConfig.GasLimit.String(), gasLimit.String())
}
