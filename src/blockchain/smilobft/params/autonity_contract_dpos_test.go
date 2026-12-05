package params

// Tests of the delegated proof of stake contract genesis (Autonity 0.10.1), ported from Autonity.
// The tests of the legacy genesis are in autonity_contract_test.go.

import (
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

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
				Treasury:    common.Address{},
				Enode:       node1.String(),
				NodeAddress: &addr1,
				BondedStake: big.NewInt(1),
			},
			{
				Treasury:    common.Address{},
				Enode:       node2.String(),
				NodeAddress: &addr2,
				BondedStake: big.NewInt(1),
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
				Treasury:    common.Address{},
				Enode:       "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				BondedStake: big.NewInt(1),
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
