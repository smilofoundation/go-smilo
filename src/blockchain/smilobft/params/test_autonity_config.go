package params

import (
	"github.com/ethereum/go-ethereum/common/math"
	"math/big"
	"net"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// Keys and a configuration of the Autonity contract which tests share (Autonity 0.13.0 has them in its
// params package, too). The consensus keys are the BLS keys of the validators.
var (
	TestNodeKeys = []string{
		"b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291",
		"a4b489752489e0f47e410b8e8cbb1ac1b56770d202ffd45b346ca8355c602c91",
		"3cfb95a9d463ee29b8470742a9718ef3298e04b367b7c796fe67cc693587d746",
		"193f20ab2451ea4e4ba0aaf83b4cff335df716247359c98562f8da68e07f7c1d",
	}
	TestConsensusKeys = []string{
		"0afbb1b94ac30db9e145eb30ee6b64d1996a31279e50005b2a470b18dae82bcb",
		"3f0e004faa78fde4627834285760652f71a85942f10b354b67dc55ea494c4e8f",
		"497409f62556016749f7518d154b01baaa0c6a34b1694a3ed55bbffed9a6f30d",
		"5d1a359c9f81b2b199e4cd972990ddf101d03ab5e44d7313b4da06d7dfc06b87",
	}

	// TestAutonityContractConfig has one validator for each of the keys above.
	TestAutonityContractConfig = &AutonityContractGenesis{
		MaxCommitteeSize: 21,
		BlockPeriod:      1,
		UnbondingPeriod:  120,
		EpochPeriod:      30,
		DelegationRate:   1200, // 12%
		Treasury:         common.Address{120},
		TreasuryFee:      1500000000000000, // 0.15%
		MinBaseFee:       InitialBaseFee,
		Operator:         common.Address{},
		// 40 million NTN to inflate
		InitialInflationReserve: (*math.HexOrDecimal256)(new(big.Int).Mul(big.NewInt(40_000_000), NTNDecimalFactor)),
	}
)

func init() {
	for i := range TestNodeKeys {
		nodeKey, _ := crypto.HexToECDSA(TestNodeKeys[i])
		address := crypto.PubkeyToAddress(nodeKey.PublicKey)
		consensusKey, _ := blst.SecretKeyFromHex(TestConsensusKeys[i])
		TestAutonityContractConfig.Validators = append(TestAutonityContractConfig.Validators, &Validator{
			NodeAddress:   &address,
			Treasury:      address,
			OracleAddress: address,
			Enode:         enode.NewV4(&nodeKey.PublicKey, net.ParseIP("0.0.0.0"), 0, 0).URLv4(),
			BondedStake:   new(big.Int).Mul(big.NewInt(10000), big.NewInt(1e18)),
			ConsensusKey:  consensusKey.PublicKey().Marshal(),
		})
	}
	if err := TestAutonityContractConfig.Prepare(AutonityVersionTendermint); err != nil {
		panic(err)
	}
}
