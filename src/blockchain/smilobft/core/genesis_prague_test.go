package core

import (
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func pragueTestGenesis(cancunTime, pragueTime *uint64) *Genesis {
	zero := big.NewInt(0)
	cfg := &params.ChainConfig{
		ChainID: big.NewInt(1337), HomesteadBlock: zero, EIP150Block: zero, EIP155Block: zero, EIP158Block: zero,
		ByzantiumBlock: zero, ConstantinopleBlock: zero, PetersburgBlock: zero, IstanbulBlock: zero,
		BerlinBlock: zero, LondonBlock: zero, Ethash: new(params.EthashConfig),
	}
	cfg.ShanghaiTime = new(uint64)
	cfg.CancunTime = cancunTime
	cfg.PragueTime = pragueTime
	return &Genesis{Config: cfg, Difficulty: big.NewInt(1), GasLimit: params.GenesisGasLimit,
		Alloc: GenesisAlloc{common.HexToAddress("0x01"): {Balance: big.NewInt(100)}}}
}

// A genesis of a chain with the Cancun fork and without the Prague fork has the hash it had before Prague (the
// value was computed with the node before the Prague fork was in), and the genesis of a Prague chain commits to no
// requests.
func TestGenesisWithoutPragueKeepsItsHash(t *testing.T) {
	block := pragueTestGenesis(new(uint64), nil).ToBlock(nil)
	enc, err := rlp.EncodeToBytes(block.Header())
	require.NoError(t, err)
	have := fmt.Sprintf("cancun root=%s rlp=%s hash=%s", block.Root().Hex(), crypto.Keccak256Hash(enc).Hex(), block.Hash().Hex())
	want := "cancun root=0x750b392ad7854180709fce35f78f2ad405eceb8d35fa31524de95249f5173a18 rlp=0x6c5d4f4e9de2d029f4bd1e06a18c8da930cc86f39e92ea10f0571babeb72fe70 hash=0x6c5d4f4e9de2d029f4bd1e06a18c8da930cc86f39e92ea10f0571babeb72fe70"
	require.Equal(t, want, have)
	require.Nil(t, block.RequestsHash())

	// the Prague fork later than the genesis: the genesis has no requests hash either
	later := new(uint64)
	*later = 100
	laterBlock := pragueTestGenesis(new(uint64), later).ToBlock(nil)
	require.Nil(t, laterBlock.RequestsHash())
	require.Equal(t, block.Hash(), laterBlock.Hash(), "a Prague time after the genesis does not change the genesis")

	// the Prague fork at the genesis
	prague := pragueTestGenesis(new(uint64), new(uint64)).ToBlock(nil)
	require.NotNil(t, prague.RequestsHash())
	require.Equal(t, types.EmptyRequestsHash, *prague.RequestsHash())
	require.NotEqual(t, block.Hash(), prague.Hash())
	require.NotNil(t, prague.BeaconRoot())
}

// The genesis file of a chain of the Prague fork: its time, the deposit contract and the blob schedule are in the
// configuration, the system contracts are in the allocation. The configuration which has none of them is not
// changed (it has no new key in its JSON apart from the zero address of the deposit contract).
func TestGenesisJSONOfPragueChain(t *testing.T) {
	file := `{
		"config": {"chainId": 1337, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0, "istanbulBlock": 0, "berlinBlock": 0, "londonBlock": 0,
			"shanghaiTime": 0, "cancunTime": 0, "pragueTime": 100,
			"depositContractAddress": "0x00000000219ab540356cbb839cbe05303d7705fa",
			"blobSchedule": {"cancun": {"target": 3, "max": 6, "baseFeeUpdateFraction": 3338477},
				"prague": {"target": 6, "max": 9, "baseFeeUpdateFraction": 5007716}}},
		"difficulty": "0x1", "gasLimit": "0x1c9c380",
		"alloc": {"0x0000F90827F1C53a10cb7A02335B175320002935": {"balance": "0x0", "nonce": "0x1", "code": "0x3373fffffffffffffffffffffffffffffffffffffffe14604657602036036042575f35600143038111604257611fff81430311604257611fff9006545f5260205ff35b5f5ffd5b5f35611fff60014303065500"}}
	}`
	var genesis Genesis
	require.NoError(t, json.Unmarshal([]byte(file), &genesis))
	config := genesis.Config
	require.NoError(t, config.CheckConfigForkOrder())
	require.Equal(t, uint64(100), *config.PragueTime)
	require.Equal(t, common.HexToAddress("0x00000000219ab540356cbb839cbe05303d7705fa"), config.DepositContractAddress)
	require.Equal(t, 9, config.BlobScheduleConfig.Prague.Max)
	require.Equal(t, uint64(5007716), config.BlobScheduleConfig.Prague.UpdateFraction)
	require.Equal(t, params.HistoryStorageCode, genesis.Alloc[params.HistoryStorageAddress].Code)
	// the genesis is before the fork: no requests hash
	require.Nil(t, genesis.ToBlock(nil).RequestsHash())
	// and the configuration goes through JSON as it came
	data, err := json.Marshal(config)
	require.NoError(t, err)
	var back params.ChainConfig
	require.NoError(t, json.Unmarshal(data, &back))
	require.Equal(t, *config.PragueTime, *back.PragueTime)
	require.Equal(t, config.BlobScheduleConfig, back.BlobScheduleConfig)
	require.Equal(t, config.DepositContractAddress, back.DepositContractAddress)
}
