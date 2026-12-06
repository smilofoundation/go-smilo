package params

import (
	"encoding/json"
	"math/big"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

func TestPrepareAutonityContract(t *testing.T) {
	key1, _ := crypto.GenerateKey()
	addr1 := crypto.PubkeyToAddress(key1.PublicKey)
	node1 := enode.NewV4(&key1.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	key2, _ := crypto.GenerateKey()
	addr2 := crypto.PubkeyToAddress(key2.PublicKey)
	node2 := enode.NewV4(&key2.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	contractConfig := AutonityContractGenesis{
		Operator: common.HexToAddress("0xff"),
		Bytecode: "some code",
		ABI:      "some abi",
		Users: []User{
			{
				Enode:   node1.String(),
				Type:    UserStakeHolder,
				Address: &addr1,
			},
			{
				Enode:   node2.String(),
				Type:    UserValidator,
				Address: &addr2,
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(""))
}

func TestPrepareAutonityContract_ParticipantHaveStake_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),
		Users: []User{
			{
				Enode: "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:  UserParticipant,
				Stake: 10,
			},
		},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_ByteCodeMissed_Fail(t *testing.T) {
	address := common.HexToAddress("0x123")
	contractConfig := AutonityContractGenesis{
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),
		Users: []User{
			{
				Address: &address,
				Enode:   "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:    UserParticipant,
			},
		},
	}

	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_InvalidAddrOrEnode_Fail(t *testing.T) {
	address := common.HexToAddress("0x123")
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),

		Users: []User{
			{
				Address: &address,
				Enode:   "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:    UserParticipant,
			},
		},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_GovernanceOperatorNotExisted_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Users:    []User{},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}
func TestPrepareAutonityContract_AddsUserAddress(t *testing.T) {
	contractConfig := &AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Users: []User{
			{
				Enode: "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:  UserValidator,
				Stake: 1,
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(""))
	require.NotNil(t, contractConfig.Users[0].Address, "Failed to add user address")
}

func TestAccountabilityGenesis(t *testing.T) {
	require.NoError(t, DefaultAccountabilityConfig.Validate(), "the default accountability genesis")

	for name, mutate := range map[string]func(*AccountabilityGenesis){
		"no slashing rate precision (the contract divides by it)": func(a *AccountabilityGenesis) { a.SlashingRatePrecision = 0 },
		"no innocence proof window":                               func(a *AccountabilityGenesis) { a.InnocenceProofSubmissionWindow = 0 },
	} {
		genesis := *DefaultAccountabilityConfig
		mutate(&genesis)
		require.Error(t, genesis.Validate(), name)
	}
}

// Autonity 0.12.1 writes the symbols of the oracle with a dash (NTN-USD), as the oracle servers do; 0.14.0 prices the
// coins in USDC (NTN-USDC). The supply control contract has every coin which can exist.
func TestDefaultGenesisOfTheSystemContracts(t *testing.T) {
	for _, symbol := range append(append([]string{}, OracleInitialSymbols...), DefaultAcuContractGenesis.Symbols...) {
		require.Contains(t, symbol, "-", "symbol %q", symbol)
		require.NotContains(t, symbol, "/", "symbol %q", symbol)
	}
	require.Contains(t, OracleInitialSymbols, "NTN-USDC")
	require.Contains(t, OracleInitialSymbols, "ATN-USDC")
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	require.Equal(t, 0, max.Cmp((*big.Int)(DefaultSupplyControlGenesis.InitialAllocation)))
	require.NoError(t, DefaultAccountabilityConfig.Validate())
	require.NoError(t, TestAccountabilityConfig.Validate())
}

// The chain config is stored in the database as JSON and read again when the node starts. The inflation curve
// convexity is negative by default (an int256 of the contract): go-ethereum's math.HexOrDecimal256 writes "-0x..." and
// does not read it, the node then found no chain config and started as another chain (the e2e tests found it).
func TestInflationCurveConvexityIsReadBack(t *testing.T) {
	config := &ChainConfig{InflationContractConfig: &InflationControllerGenesis{}}
	config.InflationContractConfig.SetDefaults()
	require.Equal(t, -1, (*big.Int)(config.InflationContractConfig.InflationCurveConvexity).Sign(), "the default is negative")

	data, err := json.Marshal(config)
	require.NoError(t, err)
	var read ChainConfig
	require.NoError(t, json.Unmarshal(data, &read), string(data))
	require.Equal(t, 0, (*big.Int)(config.InflationContractConfig.InflationCurveConvexity).Cmp((*big.Int)(read.InflationContractConfig.InflationCurveConvexity)))

	for text, want := range map[string]int64{`"-1900"`: -1900, `"-0x76c"`: -1900, `"1900"`: 1900, `"0x76c"`: 1900, `"0"`: 0, `""`: 0} {
		var value SignedHexOrDecimal256
		require.NoError(t, json.Unmarshal([]byte(text), &value), text)
		require.Equal(t, want, (*big.Int)(&value).Int64(), text)
	}
	var tooBig SignedHexOrDecimal256
	require.Error(t, json.Unmarshal([]byte(`"0x8000000000000000000000000000000000000000000000000000000000000000"`), &tooBig))
	require.Error(t, json.Unmarshal([]byte(`"-12x"`), &tooBig))
}
