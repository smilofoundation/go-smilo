package params

import (
	"github.com/stretchr/testify/require"
	"math/big"
	"net"
	"testing"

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
		Operator:         common.HexToAddress("0xff"),
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				Treasury:    common.Address{},
				Enode:       node1.String(),
				Address:     &addr1,
				BondedStake: big.NewInt(1),
			},
			{
				Treasury:    common.Address{},
				Enode:       node2.String(),
				Address:     &addr2,
				BondedStake: big.NewInt(1),
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(""))
}

func TestPrepareAutonityContract_ParticipantHaveStake_Fail(t *testing.T) {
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
		Operator:         common.HexToAddress("0xff"),
		MaxCommitteeSize: 21,
		Validators: []*Validator{
			{
				Address:     &address,
				Enode:       "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				BondedStake: big.NewInt(10),
				Treasury:    common.Address{},
			},
		},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_GovernanceOperatorNotExisted_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		MaxCommitteeSize: 21,
		Validators:       []*Validator{},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}
func TestPrepareAutonityContract_AddsUserAddress(t *testing.T) {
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
	require.NoError(t, contractConfig.Prepare(""))
	require.NotNil(t, contractConfig.Users[0].Address, "Failed to add user address")
}
