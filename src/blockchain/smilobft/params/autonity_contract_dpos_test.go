package params

// Tests of the delegated proof of stake contract genesis (Autonity 0.10.1), ported from Autonity.
// The tests of the legacy genesis are in autonity_contract_test.go.

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// testConsensusKey makes the public BLS key of a validator of a genesis.
func testConsensusKey(t *testing.T) []byte {
	t.Helper()
	key, err := blst.RandKey()
	require.NoError(t, err)
	return key.PublicKey().Marshal()
}

func TestPrepareDPoSContract(t *testing.T) {
	key1, _ := crypto.GenerateKey()
	addr1 := crypto.PubkeyToAddress(key1.PublicKey)
	node1 := enode.NewV4(&key1.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	key2, _ := crypto.GenerateKey()
	addr2 := crypto.PubkeyToAddress(key2.PublicKey)
	node2 := enode.NewV4(&key2.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	contractConfig := AutonityContractGenesis{
		Operator:         common.HexToAddress("0xff"),
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				Treasury:      common.Address{},
				Enode:         node1.String(),
				NodeAddress:   &addr1,
				OracleAddress: common.HexToAddress("0x01"),
				ConsensusKey:  testConsensusKey(t),
				BondedStake:   big.NewInt(1),
			},
			{
				Treasury:      common.Address{},
				Enode:         node2.String(),
				NodeAddress:   &addr2,
				OracleAddress: common.HexToAddress("0x02"),
				ConsensusKey:  testConsensusKey(t),
				BondedStake:   big.NewInt(1),
			},
		},
	}
	assert.NoError(t, contractConfig.Prepare(AutonityVersionTendermint))
}

func TestPrepareDPoSContract_ParticipantHaveStake_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Operator:         common.HexToAddress("0xff"),
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				Treasury: common.Address{},
				Enode:    "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
			},
		},
	}
	assert.Error(t, contractConfig.Prepare(AutonityVersionTendermint), "Expecting Prepare to return error")
}

func TestPrepareDPoSContract_InvalidAddrOrEnode_Fail(t *testing.T) {
	t.Skip("Do we need it?")
	address := common.HexToAddress("0x123")
	contractConfig := AutonityContractGenesis{
		Operator:         common.HexToAddress("0xff"),
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				NodeAddress: &address,
				Enode:       "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				BondedStake: big.NewInt(10),
				Treasury:    common.Address{},
			},
		},
	}
	assert.Error(t, contractConfig.Prepare(AutonityVersionTendermint), "Expecting Prepare to return error")
}

func TestPrepareDPoSContract_GovernanceOperatorNotExisted_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		MaxCommitteeSize: 21,
		Validators:       []*Validator{},
	}
	assert.Error(t, contractConfig.Prepare(AutonityVersionTendermint), "Expecting Prepare to return error")
}
func TestPrepareDPoSContract_AddsUserAddress(t *testing.T) {
	contractConfig := &AutonityContractGenesis{
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				Treasury:      common.Address{},
				Enode:         "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				OracleAddress: common.HexToAddress("0x01"),
				ConsensusKey:  testConsensusKey(t),
				BondedStake:   big.NewInt(1),
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(AutonityVersionTendermint))
	assert.NotNil(t, contractConfig.Validators[0].NodeAddress, "Failed to add user address")
}

func TestPrepareDPoSContract_CommitteSizeNotProvided_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Operator:   common.HexToAddress("0xff"),
		Validators: []*Validator{},
	}
	assert.Error(t, contractConfig.Prepare(AutonityVersionTendermint), "Expecting Prepare to return error")
}

// Autonity 0.13.0 onboards a validator with a consensus key: a validator of the genesis has the BLS public key.
func TestPrepareDPoSContract_ConsensusKeyIsChecked(t *testing.T) {
	validator := func(key []byte) *Validator {
		return &Validator{
			Treasury:      common.Address{},
			Enode:         "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
			OracleAddress: common.HexToAddress("0x01"),
			ConsensusKey:  key,
			BondedStake:   big.NewInt(1),
		}
	}
	prepare := func(v *Validator) error {
		config := &AutonityContractGenesis{MaxCommitteeSize: 21, Validators: []*Validator{v}}
		return config.Prepare(AutonityVersionTendermint)
	}
	require.NoError(t, prepare(validator(testConsensusKey(t))))
	require.Error(t, prepare(validator(nil)), "a validator without a consensus key")
	require.Error(t, prepare(validator([]byte{1, 2, 3})), "a consensus key which is not a BLS public key")

	noOracle := validator(testConsensusKey(t))
	noOracle.OracleAddress = common.Address{}
	require.Error(t, prepare(noOracle), "a validator without an oracle address")
}

// The consensus key of a validator is a hex string in the genesis file and bytes in the contract call.
func TestValidatorJSONHasTheConsensusKeyInHex(t *testing.T) {
	key := testConsensusKey(t)
	v := &Validator{
		OracleAddress: common.HexToAddress("0x01"),
		Enode:         "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
		ConsensusKey:  key,
	}
	data, err := json.Marshal(v)
	require.NoError(t, err)
	require.Contains(t, string(data), `"consensusKey":"0x`+hex.EncodeToString(key)+`"`)

	var back Validator
	require.NoError(t, json.Unmarshal(data, &back))
	require.Equal(t, key, back.ConsensusKey)
	require.Equal(t, v.OracleAddress, back.OracleAddress)
}

// The inflation controller of Autonity 0.14.0 is given the reserve it mints from at genesis. A genesis of an earlier
// release has none: it is zero then (nothing to mint), not a nil which the deployment dereferences. The one the
// operator wrote ("initialInflationReserve", a hex or decimal quantity) is kept.
func TestInitialInflationReserveOfTheGenesis(t *testing.T) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	node := enode.NewV4(&key.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)
	genesis := func(reserve string) *AutonityContractGenesis {
		config := &AutonityContractGenesis{
			Operator:         common.HexToAddress("0xff"),
			MaxCommitteeSize: 21,
			Validators: []*Validator{{
				Enode:         node.String(),
				NodeAddress:   &addr,
				OracleAddress: common.HexToAddress("0x01"),
				ConsensusKey:  testConsensusKey(t),
				BondedStake:   big.NewInt(1),
			}},
		}
		if reserve != "" {
			require.NoError(t, json.Unmarshal([]byte(`{"initialInflationReserve":`+reserve+`}`), config))
		}
		return config
	}

	for _, tc := range []struct {
		name, json string
		want       int64
	}{
		{"none", "", 0},
		{"hex", `"0x20000000000"`, 0x20000000000},
		{"decimal", `"1000"`, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := genesis(tc.json)
			require.NoError(t, config.Prepare(AutonityVersionTendermint))
			require.NotNil(t, config.InitialInflationReserve)
			require.Equal(t, 0, big.NewInt(tc.want).Cmp((*big.Int)(config.InitialInflationReserve)))
		})
	}
}
