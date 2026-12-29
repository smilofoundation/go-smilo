// Copyright 2019 The go-smilo Authors
// Copyright 2016 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package params

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/log"
	"golang.org/x/crypto/sha3"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params/forks"
)

// Genesis hashes to enforce below configs on.
var (
	MainnetGenesisHash = common.HexToHash("0x60a23d7e3337a9e3694af178e629cbe07cf160af3eef711e7f1c9405f38c19ab")
	TestnetGenesisHash = common.HexToHash("0x853e0fbdc73a57c3f74b5716ce778fe0dd45025d00c3f016b9cc33bac7b0d92e")
	RinkebyGenesisHash = common.HexToHash("0x6341fd3daf94b748c72ced5a5b26028f2474f5f00d824504e4fa37a75767e177")
	GoerliGenesisHash  = common.HexToHash("0xbf7e331f7f7c1dd2e05159666b3bf8bc7a8a3a9eb1d518969eab529dd9b88c1a")

	// Glienicke Default config
	GlienickeDefaultABI      = `[{"constant":false,"inputs":[{"name":"_enode","type":"string"}],"name":"RemoveEnode","outputs":[],"payable":false,"stateMutability":"nonpayable","type":"function"},{"constant":true,"inputs":[{"name":"","type":"uint256"}],"name":"enodes","outputs":[{"name":"","type":"string"}],"payable":false,"stateMutability":"view","type":"function"},{"constant":false,"inputs":[{"name":"_enode","type":"string"}],"name":"AddEnode","outputs":[],"payable":false,"stateMutability":"nonpayable","type":"function"},{"constant":true,"inputs":[],"name":"getWhitelist","outputs":[{"name":"","type":"string[]"}],"payable":false,"stateMutability":"view","type":"function"},{"constant":true,"inputs":[{"name":"s1","type":"string"},{"name":"s2","type":"string"}],"name":"compareStringsbyBytes","outputs":[{"name":"","type":"bool"}],"payable":false,"stateMutability":"pure","type":"function"},{"inputs":[{"name":"_genesisEnodes","type":"string[]"}],"payable":false,"stateMutability":"nonpayable","type":"constructor"}]`
	GlienickeDefaultBytecode = "60806040523480156200001157600080fd5b5060405162000c8738038062000c87833981018060405262000037919081019062000209565b60005b81518110156200009157600082828151811015156200005557fe5b6020908102909101810151825460018101808555600094855293839020825162000086949190920192019062000099565b50506001016200003a565b5050620002ec565b828054600181600116156101000203166002900490600052602060002090601f016020900481019282601f10620000dc57805160ff19168380011785556200010c565b828001600101855582156200010c579182015b828111156200010c578251825591602001919060010190620000ef565b506200011a9291506200011e565b5090565b6200013b91905b808211156200011a576000815560010162000125565b90565b6000601f820183136200015057600080fd5b815162000167620001618262000270565b62000249565b81815260209384019390925082018360005b83811015620001a95781518601620001928882620001b3565b845250602092830192919091019060010162000179565b5050505092915050565b6000601f82018313620001c557600080fd5b8151620001d6620001618262000291565b91508082526020830160208301858383011115620001f357600080fd5b62000200838284620002b9565b50505092915050565b6000602082840312156200021c57600080fd5b81516001604060020a038111156200023357600080fd5b62000241848285016200013e565b949350505050565b6040518181016001604060020a03811182821017156200026857600080fd5b604052919050565b60006001604060020a038211156200028757600080fd5b5060209081020190565b60006001604060020a03821115620002a857600080fd5b506020601f91909101601f19160190565b60005b83811015620002d6578181015183820152602001620002bc565b83811115620002e6576000848401525b50505050565b61098b80620002fc6000396000f30060806040526004361061006c5763ffffffff7c0100000000000000000000000000000000000000000000000000000000600035041663189da37281146100715780639890b32914610093578063ba1de5da146100c9578063d01f63f5146100e9578063e9a734ff1461010b575b600080fd5b34801561007d57600080fd5b5061009161008c36600461070e565b610138565b005b34801561009f57600080fd5b506100b36100ae3660046107b4565b610280565b6040516100c0919061089c565b60405180910390f35b3480156100d557600080fd5b506100916100e436600461070e565b610327565b3480156100f557600080fd5b506100fe61036d565b6040516100c0919061087d565b34801561011757600080fd5b5061012b61012636600461074b565b610446565b6040516100c0919061088e565b6000805460011061014857600080fd5b5060005b60005481101561027c5761020160008281548110151561016857fe5b600091825260209182902001805460408051601f60026000196101006001871615020190941693909304928301859004850281018501909152818152928301828280156101f65780601f106101cb576101008083540402835291602001916101f6565b820191906000526020600020905b8154815290600101906020018083116101d957829003601f168201915b505050505083610446565b156102745760008054600019810190811061021857fe5b9060005260206000200160008281548110151561023157fe5b90600052602060002001908054600181600116156101000203166002900461025a92919061050c565b50600080549061026e906000198301610591565b5061027c565b60010161014c565b5050565b600080548290811061028e57fe5b600091825260209182902001805460408051601f600260001961010060018716150201909416939093049283018590048502810185019091528181529350909183018282801561031f5780601f106102f45761010080835404028352916020019161031f565b820191906000526020600020905b81548152906001019060200180831161030257829003601f168201915b505050505081565b60008054600181018083559180528251610368917f290decd9548b62a8d60345a988386fc84ba6bc95484008f6362f93160ef3e563019060208501906105b5565b505050565b60606000805480602002602001604051908101604052809291908181526020016000905b8282101561043c5760008481526020908190208301805460408051601f60026000196101006001871615020190941693909304928301859004850281018501909152818152928301828280156104285780601f106103fd57610100808354040283529160200191610428565b820191906000526020600020905b81548152906001019060200180831161040b57829003601f168201915b505050505081526020019060010190610391565b5050505090505b90565b6000816040518082805190602001908083835b602083106104785780518252601f199092019160209182019101610459565b51815160209384036101000a6000190180199092169116179052604051919093018190038120885190955088945090928392508401908083835b602083106104d15780518252601f1990920191602091820191016104b2565b6001836020036101000a0380198251168184511680821785525050505050509050019150506040518091039020600019161490505b92915050565b828054600181600116156101000203166002900490600052602060002090601f016020900481019282601f106105455780548555610581565b8280016001018555821561058157600052602060002091601f016020900482015b82811115610581578254825591600101919060010190610566565b5061058d929150610623565b5090565b8154818355818111156103685760008381526020902061036891810190830161063d565b828054600181600116156101000203166002900490600052602060002090601f016020900481019282601f106105f657805160ff1916838001178555610581565b82800160010185558215610581579182015b82811115610581578251825591602001919060010190610608565b61044391905b8082111561058d5760008155600101610629565b61044391905b8082111561058d5760006106578282610660565b50600101610643565b50805460018160011615610100020316600290046000825580601f1061068657506106a4565b601f0160209004906000526020600020908101906106a49190610623565b50565b6000601f820183136106b857600080fd5b81356106cb6106c6826108d4565b6108ad565b915080825260208301602083018583830111156106e757600080fd5b6106f283828461090b565b50505092915050565b60006107078235610443565b9392505050565b60006020828403121561072057600080fd5b813567ffffffffffffffff81111561073757600080fd5b610743848285016106a7565b949350505050565b6000806040838503121561075e57600080fd5b823567ffffffffffffffff81111561077557600080fd5b610781858286016106a7565b925050602083013567ffffffffffffffff81111561079e57600080fd5b6107aa858286016106a7565b9150509250929050565b6000602082840312156107c657600080fd5b600061074384846106fb565b60006107dd82610902565b808452602084019350836020820285016107f6856108fc565b60005b8481101561082d578383038852610811838351610848565b925061081c826108fc565b6020989098019791506001016107f9565b50909695505050505050565b61084281610906565b82525050565b600061085382610902565b808452610867816020860160208601610917565b61087081610947565b9093016020019392505050565b6020808252810161070781846107d2565b602081016105068284610839565b602080825281016107078184610848565b60405181810167ffffffffffffffff811182821017156108cc57600080fd5b604052919050565b600067ffffffffffffffff8211156108eb57600080fd5b506020601f91909101601f19160190565b60200190565b5190565b151590565b82818337506000910152565b60005b8381101561093257818101518382015260200161091a565b83811115610941576000848401525b50505050565b601f01601f1916905600a265627a7a72305820964f5cc22f1190ee37bff2da4fb93a5ec323c47cf5f68a08c1483c225b9fb26d6c6578706572696d656e74616cf50037"
	GlienickeDefaultDeployer = common.BytesToAddress([]byte{13, 37})
)

// TrustedCheckpoints associates each known checkpoint with the genesis hash of
// the chain it belongs to.
var TrustedCheckpoints = map[common.Hash]*TrustedCheckpoint{
	MainnetGenesisHash: nil,
	TestnetGenesisHash: nil,
	RinkebyGenesisHash: RinkebyTrustedCheckpoint,
	GoerliGenesisHash:  GoerliTrustedCheckpoint,
}

// CheckpointOracles associates each known checkpoint oracles with the genesis hash of
// the chain it belongs to.
var CheckpointOracles = map[common.Hash]*CheckpointOracleConfig{
	MainnetGenesisHash: nil,
	TestnetGenesisHash: nil,
	RinkebyGenesisHash: RinkebyCheckpointOracle,
	GoerliGenesisHash:  GoerliCheckpointOracle,
}

type MaxCodeConfigStruct struct {
	Block *big.Int `json:"block,omitempty"`
	Size  uint64   `json:"size,omitempty"`
}

var (
	// MainnetChainConfig is the chain parameters to run a node on the main network.  THIS IS VALID ONLY FOR ETH MAINNET
	MainnetChainConfig = &ChainConfig{
		ChainID:             big.NewInt(1),
		HomesteadBlock:      big.NewInt(1_150_000),
		DAOForkBlock:        big.NewInt(1_920_000),
		DAOForkSupport:      true,
		EIP150Block:         big.NewInt(2_463_000),
		EIP155Block:         big.NewInt(2675000),
		EIP158Block:         big.NewInt(2675000),
		ByzantiumBlock:      big.NewInt(4370000),
		ConstantinopleBlock: big.NewInt(7280000),
		PetersburgBlock:     big.NewInt(7280000),
		IstanbulBlock:       nil,
		Ethash:              new(EthashConfig),
	}

	// MainnetTrustedCheckpoint contains the light client trusted checkpoint for the main network.
	//MainnetTrustedCheckpoint = &TrustedCheckpoint{
	//	SectionIndex: 246,
	//	SectionHead:  common.HexToHash("0xb86fbe8a2b1f3c576d06fe1721cd976f98ac1cbf1823da16ef74811e85fd44ac"),
	//	CHTRoot:      common.HexToHash("0xe99b397f908a391d0d6bd41d1c19cea4bf5051a9695c94d58de44c538d7a1037"),
	//	BloomRoot:    common.HexToHash("0xa1c1e064ccc16690c5fbabf600c4c7ebb2d8e8fcc674e59365087a77fb391a47"),
	//}

	// MainnetCheckpointOracle contains a set of configs for the main network oracle.
	//MainnetCheckpointOracle = &CheckpointOracleConfig{
	//	Address: common.HexToAddress("0x9a9070028361F7AAbeB3f2F2Dc07F82C4a98A02a"),
	//	Signers: []common.Address{
	//		common.HexToAddress("0x1b2C260efc720BE89101890E4Db589b44E950527"), // Peter
	//		common.HexToAddress("0x78d1aD571A1A09D60D9BBf25894b44e4C8859595"), // Martin
	//		common.HexToAddress("0x286834935f4A8Cfb4FF4C77D5770C2775aE2b0E7"), // Zsolt
	//		common.HexToAddress("0xb86e2B0Ab5A4B1373e40c51A7C712c70Ba2f9f8E"), // Gary
	//		common.HexToAddress("0x0DF8fa387C602AE62559cC4aFa4972A7045d6707"), // Guillaume
	//	},
	//	Threshold: 2,
	//}

	// TestnetChainConfig contains the chain parameters to run a node on the Smilo test network.
	//
	// The forks are all on from the first block. Their blocks must not go down in
	// the order of CheckConfigForkOrder, or the node doesn't start.
	TestnetChainConfig = &ChainConfig{
		HomesteadBlock:       big.NewInt(0),
		EIP150Block:          big.NewInt(0),
		EIP155Block:          big.NewInt(0),
		EIP158Block:          big.NewInt(0),
		ByzantiumBlock:       big.NewInt(0),
		ConstantinopleBlock:  big.NewInt(0),
		PetersburgBlock:      big.NewInt(0),
		SixtySixPercentBlock: big.NewInt(310000),

		Sport: &SportConfig{
			Epoch:         30000,
			SpeakerPolicy: 0,
			MinFunds:      10000,
		},

		IsSmilo:       true,
		IsGas:         true,
		IsGasRefunded: true,

		ChainID: big.NewInt(10),

		RequiredMinFunds: 1,
		IstanbulBlock:    nil,
		Ethash:           new(EthashConfig),
	}

	// TestnetTrustedCheckpoint contains the light client trusted checkpoint for the Ropsten test network.
	//TestnetTrustedCheckpoint = &TrustedCheckpoint{
	//Name: "testnet",
	//SectionIndex: 148,
	//SectionHead:  common.HexToHash("0x4d3181bedb6aa96a6f3efa866c71f7802400d0fb4a6906946c453630d850efc0"),
	//CHTRoot:      common.HexToHash("0x25df2f9d63a5f84b2852988f0f0f7af5a7877da061c11b85c812780b5a27a5ec"),
	//BloomRoot:    common.HexToHash("0x0584834e5222471a06c669d210e302ca602780eaaddd04634fd65471c2a91419"),
	//}

	// TestnetCheckpointOracle contains a set of configs for the Ropsten test network oracle.
	//TestnetCheckpointOracle = &CheckpointOracleConfig{
	//	Address: common.HexToAddress("0xEF79475013f154E6A65b54cB2742867791bf0B84"),
	//	Signers: []common.Address{
	//		common.HexToAddress("0x32162F3581E88a5f62e8A61892B42C46E2c18f7b"), // Peter
	//		common.HexToAddress("0x78d1aD571A1A09D60D9BBf25894b44e4C8859595"), // Martin
	//		common.HexToAddress("0x286834935f4A8Cfb4FF4C77D5770C2775aE2b0E7"), // Zsolt
	//		common.HexToAddress("0xb86e2B0Ab5A4B1373e40c51A7C712c70Ba2f9f8E"), // Gary
	//		common.HexToAddress("0x0DF8fa387C602AE62559cC4aFa4972A7045d6707"), // Guillaume
	//	},
	//	Threshold: 2,
	//}

	// RinkebyChainConfig contains the chain parameters to run a node on the Rinkeby test network.
	RinkebyChainConfig = &ChainConfig{
		ChainID:             big.NewInt(4),
		HomesteadBlock:      big.NewInt(1),
		DAOForkBlock:        nil,
		DAOForkSupport:      true,
		EIP150Block:         big.NewInt(2),
		EIP155Block:         big.NewInt(3),
		EIP158Block:         big.NewInt(3),
		ByzantiumBlock:      big.NewInt(1035301),
		ConstantinopleBlock: big.NewInt(3660663),
		PetersburgBlock:     big.NewInt(4321234),
		IstanbulBlock:       nil,
		Clique: &CliqueConfig{
			Period: 15,
			Epoch:  30000,
		},
	}

	// RinkebyTrustedCheckpoint contains the light client trusted checkpoint for the Rinkeby test network.
	RinkebyTrustedCheckpoint = &TrustedCheckpoint{
		SectionIndex: 142,
		SectionHead:  common.HexToHash("0xf7e3946d54c3040d391edd61a855fec7293f9d0b51445ede88562f2dc2edce3f"),
		CHTRoot:      common.HexToHash("0xb2beee185e3ecada83eb69f72cbcca3e0978dbc8da5cdb3e34a71b3d597815d0"),
		BloomRoot:    common.HexToHash("0x3970039fee31eb0542090030d1567cc99b8051572d51899db4d91619ca26f0cb"),
	}

	// RinkebyCheckpointOracle contains a set of configs for the Rinkeby test network oracle.
	RinkebyCheckpointOracle = &CheckpointOracleConfig{
		Address: common.HexToAddress("0xebe8eFA441B9302A0d7eaECc277c09d20D684540"),
		Signers: []common.Address{
			common.HexToAddress("0xd9c9cd5f6779558b6e0ed4e6acf6b1947e7fa1f3"), // Peter
			common.HexToAddress("0x78d1aD571A1A09D60D9BBf25894b44e4C8859595"), // Martin
			common.HexToAddress("0x286834935f4A8Cfb4FF4C77D5770C2775aE2b0E7"), // Zsolt
			common.HexToAddress("0xb86e2B0Ab5A4B1373e40c51A7C712c70Ba2f9f8E"), // Gary
		},
		Threshold: 2,
	}

	// GoerliChainConfig contains the chain parameters to run a node on the Görli test network.
	GoerliChainConfig = &ChainConfig{
		ChainID:             big.NewInt(5),
		HomesteadBlock:      big.NewInt(0),
		DAOForkBlock:        nil,
		DAOForkSupport:      true,
		EIP150Block:         big.NewInt(0),
		EIP155Block:         big.NewInt(0),
		EIP158Block:         big.NewInt(0),
		ByzantiumBlock:      big.NewInt(0),
		ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock:     big.NewInt(0),
		IstanbulBlock:       nil,
		Clique: &CliqueConfig{
			Period: 15,
			Epoch:  30000,
		},
	}

	// GoerliTrustedCheckpoint contains the light client trusted checkpoint for the Görli test network.
	GoerliTrustedCheckpoint = &TrustedCheckpoint{
		SectionIndex: 26,
		SectionHead:  common.HexToHash("0xd0c206e064c8efea930d97e56786af95354ea481b35294a20e5a340937e4c2c9"),
		CHTRoot:      common.HexToHash("0xce7235999aa8d73c4493b8f397474dafc627652a790dec60c4a968e2dfa5d7be"),
		BloomRoot:    common.HexToHash("0xc1ac19553473ebb07325b5092a09277d62e9ffe159166a1c6fbec614c4dfd885"),
	}

	// GoerliCheckpointOracle contains a set of configs for the Goerli test network oracle.
	GoerliCheckpointOracle = &CheckpointOracleConfig{
		Address: common.HexToAddress("0x18CA0E045F0D772a851BC7e48357Bcaab0a0795D"),
		Signers: []common.Address{
			common.HexToAddress("0x4769bcaD07e3b938B7f43EB7D278Bc7Cb9efFb38"), // Peter
			common.HexToAddress("0x78d1aD571A1A09D60D9BBf25894b44e4C8859595"), // Martin
			common.HexToAddress("0x286834935f4A8Cfb4FF4C77D5770C2775aE2b0E7"), // Zsolt
			common.HexToAddress("0xb86e2B0Ab5A4B1373e40c51A7C712c70Ba2f9f8E"), // Gary
			common.HexToAddress("0x0DF8fa387C602AE62559cC4aFa4972A7045d6707"), // Guillaume
		},
		Threshold: 2,
	}

	// SportChainConfig contains the chain parameters to run a node on the Sport network.
	// The forks are all on from the first block, as in TestnetChainConfig.
	SportChainConfig = &ChainConfig{
		HomesteadBlock:      big.NewInt(0),
		EIP150Block:         big.NewInt(0),
		EIP155Block:         big.NewInt(0),
		EIP158Block:         big.NewInt(0),
		ByzantiumBlock:      big.NewInt(0),
		ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock:     big.NewInt(0),

		SixtySixPercentBlock: big.NewInt(2000000),

		Sport: &SportConfig{
			Epoch:         30000,
			SpeakerPolicy: 0,
			MinFunds:      20000,
		},

		IsSmilo:       true,
		IsGas:         true,
		IsGasRefunded: true,

		ChainID: big.NewInt(20080914),

		RequiredMinFunds: 1,
	}

	//// SportTrustedCheckpoint contains the light client trusted checkpoint for the Smilo test network.
	//SportTrustedCheckpoint = &TrustedCheckpoint{
	//	Name:         "smilo",
	//	SectionIndex: 0,
	//	SectionHead:  common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000000"),
	//	CHTRoot:      common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000000"),
	//	BloomRoot:    common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000000"),
	//}

	// AllEthashProtocolChanges contains every protocol change (EIPs) introduced
	// and accepted by the Ethereum core developers into the Ethash consensus.
	//
	// This configuration is intentionally not using keyed fields to force anyone
	// adding flags to the config to also have to set these fields.
	AllEthashProtocolChanges = &ChainConfig{
		ChainID:                      big.NewInt(20080914),
		HomesteadBlock:               big.NewInt(0),
		DAOForkBlock:                 nil,
		DAOForkSupport:               false,
		EIP150Block:                  big.NewInt(0),
		EIP155Block:                  big.NewInt(0),
		EIP158Block:                  big.NewInt(0),
		SixtySixPercentBlock:         big.NewInt(0),
		ByzantiumBlock:               big.NewInt(0),
		ConstantinopleBlock:          big.NewInt(0),
		PetersburgBlock:              big.NewInt(0),
		IstanbulBlock:                nil,
		MuirGlacierBlock:             nil,
		BerlinBlock:                  nil,
		LondonBlock:                  nil,
		EWASMBlock:                   nil,
		Ethash:                       new(EthashConfig),
		Clique:                       nil,
		Sport:                        nil,
		IsSmilo:                      false,
		IsGas:                        true,
		IsGasRefunded:                false,
		RequiredMinFunds:             0,
		CustomTransactionSizeLimit:   32,
		MaxCodeSize:                  32,
		Tendermint:                   nil,
		AutonityContractConfig:       nil,
		Istanbul:                     nil,
		SportDAO:                     nil,
		QIP714Block:                  nil,
		MaxCodeSizeChangeBlock:       big.NewInt(0),
		MaxCodeSizeConfig:            nil,
		AccountabilityConfig:         nil,
		OracleContractConfig:         nil,
		ASM:                          AsmConfig{},
		TestMode:                     false,
		InflationContractConfig:      nil,
		OmissionAccountabilityConfig: nil,
	}

	// AllCliqueProtocolChanges contains every protocol change (EIPs) introduced
	// and accepted by the Ethereum core developers into the Clique consensus.
	//
	// This configuration is intentionally not using keyed fields to force anyone
	// adding flags to the config to also have to set these fields.
	AllCliqueProtocolChanges = &ChainConfig{
		ChainID:                      big.NewInt(1337),
		HomesteadBlock:               big.NewInt(0),
		DAOForkBlock:                 nil,
		DAOForkSupport:               false,
		EIP150Block:                  big.NewInt(0),
		EIP155Block:                  big.NewInt(0),
		EIP158Block:                  big.NewInt(0),
		SixtySixPercentBlock:         big.NewInt(0),
		ByzantiumBlock:               big.NewInt(0),
		ConstantinopleBlock:          big.NewInt(0),
		PetersburgBlock:              big.NewInt(0),
		IstanbulBlock:                big.NewInt(0),
		MuirGlacierBlock:             big.NewInt(0),
		BerlinBlock:                  nil,
		LondonBlock:                  nil,
		EWASMBlock:                   nil,
		Ethash:                       nil,
		Clique:                       &CliqueConfig{Period: 0, Epoch: 30000},
		Sport:                        nil,
		IsSmilo:                      false,
		IsGas:                        false,
		IsGasRefunded:                false,
		RequiredMinFunds:             0,
		CustomTransactionSizeLimit:   32,
		MaxCodeSize:                  32,
		Tendermint:                   nil,
		AutonityContractConfig:       nil,
		Istanbul:                     nil,
		SportDAO:                     nil,
		QIP714Block:                  nil,
		MaxCodeSizeChangeBlock:       big.NewInt(0),
		MaxCodeSizeConfig:            nil,
		AccountabilityConfig:         nil,
		OracleContractConfig:         nil,
		ASM:                          AsmConfig{},
		TestMode:                     false,
		InflationContractConfig:      nil,
		OmissionAccountabilityConfig: nil,
	}

	TestChainConfig = &ChainConfig{
		ChainID:                      big.NewInt(10),
		HomesteadBlock:               big.NewInt(0),
		DAOForkBlock:                 nil,
		DAOForkSupport:               false,
		EIP150Block:                  big.NewInt(0),
		EIP155Block:                  big.NewInt(0),
		EIP158Block:                  big.NewInt(0),
		SixtySixPercentBlock:         big.NewInt(0),
		ByzantiumBlock:               big.NewInt(0),
		ConstantinopleBlock:          big.NewInt(0),
		PetersburgBlock:              big.NewInt(0),
		IstanbulBlock:                big.NewInt(0),
		MuirGlacierBlock:             big.NewInt(0),
		BerlinBlock:                  nil,
		LondonBlock:                  nil,
		EWASMBlock:                   nil,
		Ethash:                       new(EthashConfig),
		Clique:                       nil,
		Sport:                        nil,
		IsSmilo:                      false,
		IsGas:                        true,
		IsGasRefunded:                false,
		RequiredMinFunds:             0,
		CustomTransactionSizeLimit:   32,
		MaxCodeSize:                  32,
		Tendermint:                   nil,
		AutonityContractConfig:       nil,
		Istanbul:                     nil,
		SportDAO:                     nil,
		QIP714Block:                  nil,
		MaxCodeSizeChangeBlock:       big.NewInt(0),
		MaxCodeSizeConfig:            nil,
		AccountabilityConfig:         nil,
		OracleContractConfig:         nil,
		ASM:                          AsmConfig{},
		TestMode:                     false,
		InflationContractConfig:      nil,
		OmissionAccountabilityConfig: nil,
	}
	// MergedTestChainConfig contains every protocol change (EIPs) introduced
	// and accepted by the Ethereum core developers for testing purposes, up to Cancun.
	MergedTestChainConfig = &ChainConfig{
		ChainID:                       big.NewInt(1),
		HomesteadBlock:                big.NewInt(0),
		DAOForkBlock:                  nil,
		DAOForkSupport:                false,
		EIP150Block:                   big.NewInt(0),
		EIP155Block:                   big.NewInt(0),
		EIP158Block:                   big.NewInt(0),
		SixtySixPercentBlock:          big.NewInt(0),
		ByzantiumBlock:                big.NewInt(0),
		ConstantinopleBlock:           big.NewInt(0),
		PetersburgBlock:               big.NewInt(0),
		IstanbulBlock:                 big.NewInt(0),
		MuirGlacierBlock:              big.NewInt(0),
		BerlinBlock:                   big.NewInt(0),
		LondonBlock:                   big.NewInt(0),
		ArrowGlacierBlock:             big.NewInt(0),
		GrayGlacierBlock:              big.NewInt(0),
		MergeNetsplitBlock:            big.NewInt(0),
		ShanghaiTime:                  newUint64(0),
		CancunTime:                    newUint64(0),
		PragueTime:                    nil,
		TerminalTotalDifficulty:       big.NewInt(0),
		TerminalTotalDifficultyPassed: true,
		Ethash:                        new(EthashConfig),
		Clique:                        nil,
		IsGas:                         true,
		CustomTransactionSizeLimit:    32,
		MaxCodeSize:                   32,
		MaxCodeSizeChangeBlock:        big.NewInt(0),
	}

	TestRules = TestChainConfig.Rules(new(big.Int), false, 0)

	SmiloTestChainConfig = &ChainConfig{
		ChainID:                      big.NewInt(10),
		HomesteadBlock:               big.NewInt(0),
		DAOForkBlock:                 nil,
		DAOForkSupport:               false,
		EIP150Block:                  big.NewInt(0),
		EIP155Block:                  big.NewInt(0),
		EIP158Block:                  big.NewInt(0),
		SixtySixPercentBlock:         big.NewInt(300000),
		ByzantiumBlock:               big.NewInt(0),
		ConstantinopleBlock:          big.NewInt(0),
		PetersburgBlock:              big.NewInt(0),
		IstanbulBlock:                big.NewInt(0),
		MuirGlacierBlock:             big.NewInt(0),
		BerlinBlock:                  nil,
		LondonBlock:                  nil,
		EWASMBlock:                   nil,
		Ethash:                       new(EthashConfig),
		Clique:                       nil,
		Sport:                        nil,
		IsSmilo:                      true,
		IsGas:                        true,
		IsGasRefunded:                false,
		RequiredMinFunds:             0,
		CustomTransactionSizeLimit:   64,
		MaxCodeSize:                  32,
		Tendermint:                   nil,
		AutonityContractConfig:       nil,
		Istanbul:                     nil,
		SportDAO:                     nil,
		QIP714Block:                  nil,
		MaxCodeSizeChangeBlock:       big.NewInt(0),
		MaxCodeSizeConfig:            nil,
		AccountabilityConfig:         nil,
		OracleContractConfig:         nil,
		ASM:                          AsmConfig{},
		TestMode:                     false,
		InflationContractConfig:      nil,
		OmissionAccountabilityConfig: nil,
	}
)

// TrustedCheckpoint represents a set of post-processed trie roots (CHT and
// BloomTrie) associated with the appropriate section index and head hash. It is
// used to start light syncing from this checkpoint and avoid downloading the
// entire header chain while still being able to securely access old headers/logs.
type TrustedCheckpoint struct {
	SectionIndex uint64      `json:"sectionIndex"`
	SectionHead  common.Hash `json:"sectionHead"`
	CHTRoot      common.Hash `json:"chtRoot"`
	BloomRoot    common.Hash `json:"bloomRoot"`
}

// HashEqual returns an indicator comparing the itself hash with given one.
func (c *TrustedCheckpoint) HashEqual(hash common.Hash) bool {
	if c.Empty() {
		return hash == common.Hash{}
	}
	return c.Hash() == hash
}

// Hash returns the hash of checkpoint's four key fields(index, sectionHead, chtRoot and bloomTrieRoot).
func (c *TrustedCheckpoint) Hash() common.Hash {
	var sectionIndex [8]byte
	binary.BigEndian.PutUint64(sectionIndex[:], c.SectionIndex)

	w := sha3.NewLegacyKeccak256()
	w.Write(sectionIndex[:])
	w.Write(c.SectionHead[:])
	w.Write(c.CHTRoot[:])
	w.Write(c.BloomRoot[:])

	var h common.Hash
	w.Sum(h[:0])
	return h
}

// Empty returns an indicator whether the checkpoint is regarded as empty.
func (c *TrustedCheckpoint) Empty() bool {
	return c.SectionHead == (common.Hash{}) || c.CHTRoot == (common.Hash{}) || c.BloomRoot == (common.Hash{})
}

// CheckpointOracleConfig represents a set of checkpoint contract(which acts as an oracle)
// config which used for light client checkpoint syncing.
type CheckpointOracleConfig struct {
	Address   common.Address   `json:"address"`
	Signers   []common.Address `json:"signers"`
	Threshold uint64           `json:"threshold"`
}

// ChainConfig is the core config which determines the blockchain settings.
//
// ChainConfig is stored in the database on a per block basis. This means
// that any network, identified by its genesis block, can have its own
// set of configuration options.
type ChainConfig struct {
	ChainID *big.Int `json:"chainId"` // chainId identifies the current chain and is used for replay protection

	HomesteadBlock *big.Int `json:"homesteadBlock,omitempty"` // Homestead switch block (nil = no fork, 0 = already homestead)

	DAOForkBlock   *big.Int `json:"daoForkBlock,omitempty"`   // TheDAO hard-fork switch block (nil = no fork)
	DAOForkSupport bool     `json:"daoForkSupport,omitempty"` // Whether the nodes supports or opposes the DAO hard-fork

	// EIP150 implements the Gas price changes (https://github.com/ethereum/EIPs/issues/150)
	EIP150Block *big.Int `json:"eip150Block,omitempty"` // EIP150 HF block (nil = no fork)
	EIP155Block *big.Int `json:"eip155Block,omitempty"` // EIP155 HF block
	EIP158Block *big.Int `json:"eip158Block,omitempty"` // EIP158 HF block

	SixtySixPercentBlock *big.Int `json:"sixtySixPercentBlock"` // The 66% switch block (nil = no fork)

	ByzantiumBlock      *big.Int `json:"byzantiumBlock,omitempty"`      // Byzantium switch block (nil = no fork, 0 = already on byzantium)
	ConstantinopleBlock *big.Int `json:"constantinopleBlock,omitempty"` // Constantinople switch block (nil = no fork, 0 = already activated)
	PetersburgBlock     *big.Int `json:"petersburgBlock,omitempty"`     // Petersburg switch block (nil = same as Constantinople)
	IstanbulBlock       *big.Int `json:"istanbulBlock,omitempty"`       // Istanbul switch block (nil = no fork, 0 = already on istanbul)
	MuirGlacierBlock    *big.Int `json:"muirGlacierBlock,omitempty"`    // Eip-2384 (bomb delay) switch block (nil = no fork, 0 = already activated)
	BerlinBlock         *big.Int `json:"berlinBlock,omitempty"`         // Berlin switch block (nil = no fork, 0 = already on berlin)
	LondonBlock         *big.Int `json:"londonBlock,omitempty"`         // London switch block (nil = no fork, 0 = already on london)
	ArrowGlacierBlock   *big.Int `json:"arrowGlacierBlock,omitempty"`   // Eip-4345 (bomb delay) switch block (nil = no fork, 0 = already activated)
	GrayGlacierBlock    *big.Int `json:"grayGlacierBlock,omitempty"`    // Eip-5133 (bomb delay) switch block (nil = no fork, 0 = already activated)
	MergeNetsplitBlock  *big.Int `json:"mergeNetsplitBlock,omitempty"`  // Virtual fork after The Merge to use as a network splitter

	// Fork scheduling was switched from blocks to timestamps here

	ShanghaiTime *uint64 `json:"shanghaiTime,omitempty"` // Shanghai switch time (nil = no fork, 0 = already on shanghai)
	CancunTime   *uint64 `json:"cancunTime,omitempty"`   // Cancun switch time (nil = no fork, 0 = already on cancun)
	PragueTime   *uint64 `json:"pragueTime,omitempty"`   // Prague switch time (nil = no fork, 0 = already on prague)

	// DepositContractAddress is the address of the deposit contract of EIP-6110: a Prague block
	// turns the logs it emits into deposit requests. The zero address (the default) means no
	// deposit contract, so a Prague block of a chain without one has no deposit requests.
	DepositContractAddress common.Address `json:"depositContractAddress,omitempty"`

	// BlobScheduleConfig is the target and the maximum number of blobs per block of each fork
	// with blobs (EIP-7840). Missing entries mean the defaults of the fork.
	BlobScheduleConfig *BlobScheduleConfig `json:"blobSchedule,omitempty"`

	// TerminalTotalDifficulty is the amount of total difficulty reached by the network that triggers the consensus upgrade.
	TerminalTotalDifficulty *big.Int `json:"terminalTotalDifficulty,omitempty"`

	// TerminalTotalDifficultyPassed is a flag specifying that the network already passed the terminal total difficulty.
	// Its purpose is to disable legacy sync without having seen the TTD locally.
	TerminalTotalDifficultyPassed bool `json:"terminalTotalDifficultyPassed,omitempty"`

	EWASMBlock *big.Int `json:"ewasmBlock,omitempty"` // EWASM switch block (nil = no fork, 0 = already activated)

	// Various consensus engines
	Ethash *EthashConfig `json:"ethash,omitempty"`
	Clique *CliqueConfig `json:"clique,omitempty"`
	Sport  *SportConfig  `json:"sport,omitempty"`

	IsSmilo bool `json:"isSmilo"`

	IsGas         bool `json:"isGas"`         //true for when using gas, false when not using any
	IsGasRefunded bool `json:"isGasRefunded"` //true for when using gas and refund is enabled, false when not refundable

	// NoSmiloPay makes the chain an Ethereum chain as far as fees and state go: gas is paid in coin only (no
	// SmiloPay is needed, taken or given back, and the pools do not ask for it), and the accounts of the state are
	// the four fields of Ethereum (nonce, balance, storage root, code hash), so the state roots, and the genesis
	// hash, are the ones of go-ethereum. It is the setting of a chain which has to be shared with go-ethereum
	// nodes. It is a flag of the genesis, for the whole life of the chain, and defaults to off (SmiloPay applies,
	// docs/fees.md). The encoding of the accounts is a setting of the process: a node runs one chain.
	NoSmiloPay bool `json:"noSmiloPay,omitempty"`

	// ReceiptsLimitBlock is the first block whose receipts may not be above MaxBlockReceiptsSize, nil: never. A node
	// which snap syncs gets the receipts of a block in one message of at most 10 MiB, and the gas limit alone does not
	// keep them below that: log data costs 8 gas a byte.
	ReceiptsLimitBlock *big.Int `json:"receiptsLimitBlock,omitempty"`

	RequiredMinFunds           int64  `json:"required_min_funds"` // 1e16 -> 1 -> 1e16
	CustomTransactionSizeLimit uint64 `json:"custom_transaction_size_limit"`
	MaxCodeSize                uint64 `json:"maxCodeSize"` // Quorum -  maximum CodeSize of contract

	Tendermint             *TendermintConfig        `json:"tendermint,omitempty"`
	AutonityContractConfig *AutonityContractGenesis `json:"autonityContract,omitempty"`
	Istanbul               *IstanbulConfig          `json:"istanbul,omitempty"`
	QBFT                   *QBFTConfig              `json:"qbft,omitempty"`
	HotStuff               *HotStuffConfig          `json:"hotstuff,omitempty"`
	Raft                   *RaftConfig              `json:"raft,omitempty"`
	Jolteon                *JolteonConfig           `json:"jolteon,omitempty"`
	ChainedHotStuff        *ChainedHotStuffConfig   `json:"chainedhotstuff,omitempty"`
	MonadBFT               *MonadBFTConfig          `json:"monadbft,omitempty"`
	FastHotStuff           *FastHotStuffConfig      `json:"fasthotstuff,omitempty"`
	ZBFT                   *ZBFTConfig              `json:"zbft,omitempty"`
	PoW                    *PoWConfig               `json:"pow,omitempty"`
	SportDAO               *SportDAOConfig          `json:"sportdao,omitempty"`

	// Quorum
	//
	// QIP714Block implements the permissions related changes
	QIP714Block            *big.Int `json:"qip714Block,omitempty"`
	MaxCodeSizeChangeBlock *big.Int `json:"maxCodeSizeChangeBlock,omitempty"`
	// to track multiple changes to maxCodeSize
	MaxCodeSizeConfig []MaxCodeConfigStruct `json:"maxCodeSizeConfig,omitempty"`
	// Quorum

	// The other system contracts of the Tendermint chains (Autonity 0.12.0), deployed with the
	// Autonity contract at genesis. The Autonity contract itself is AutonityContractConfig.
	AccountabilityConfig *AccountabilityGenesis `json:"accountability,omitempty"`
	OracleContractConfig *OracleContractGenesis `json:"oracle,omitempty"`
	ASM                  AsmConfig              `json:"asm,omitempty"`

	// TestMode skips the check of the caller of the protocol only precompiled contracts: tests call them directly.
	TestMode bool `json:"testMode,omitempty"`

	// The inflation controller and the vesting contracts (Autonity 0.14.0); the genesis takes defaults when missing.
	InflationContractConfig      *InflationControllerGenesis    `json:"inflation,omitempty"`
	OmissionAccountabilityConfig *OmissionAccountabilityGenesis `json:"omissionAccountability,omitempty"`
}

// setDefaultsMu serializes SetDefaults. The nodes of one process (a test network, a tool which starts several) share the one
// genesis config, and SetDefaults writes its sections one field after the other: a second call between the write of the ABI of the
// oracle and the write of its bytecode read "only one of them is set" and ended the process with log.Crit.
var setDefaultsMu sync.Mutex

// SetDefaults fills the genesis parameters of the protocol contracts which are missing (Autonity 1.1.1). It is safe to call from
// several goroutines on the same config.
func (c *ChainConfig) SetDefaults() {
	if err := c.setDefaults(); err != nil {
		log.Crit("Error with Oracle Contract configuration", "err", err)
	}
}

func (c *ChainConfig) setDefaults() error {
	setDefaultsMu.Lock()
	defer setDefaultsMu.Unlock()
	// accountability
	if c.AccountabilityConfig == nil {
		log.Info("Using default genesis parameters for the Accountability Contract")
		c.AccountabilityConfig = DefaultAccountabilityConfig
	}
	// oracle
	if c.OracleContractConfig == nil {
		log.Info("Using default genesis parameters for the Oracle Contract")
		oracle := *DefaultGenesisOracleConfig
		// The contract needs two vote periods in an epoch: a genesis of an earlier release with a short epoch and no
		// oracle section gets a vote period which fits.
		if c.AutonityContractConfig != nil {
			if epoch := c.AutonityContractConfig.EpochPeriod; epoch >= 2 && oracle.VotePeriod*2 > epoch {
				oracle.VotePeriod = epoch / 2
				log.Warn("The epoch is shorter than two default vote periods of the oracle, using a shorter vote period",
					"epoch", epoch, "votePeriod", oracle.VotePeriod)
			}
		}
		c.OracleContractConfig = &oracle
	}
	if err := c.OracleContractConfig.SetDefaults(); err != nil {
		return err
	}
	// ACU
	if c.ASM.ACUContractConfig == nil {
		log.Info("Config missing, using default parameters for the ACU contract")
		c.ASM.ACUContractConfig = DefaultAcuContractGenesis
	} else {
		c.ASM.ACUContractConfig.SetDefaults()
	}
	// Supply Control
	if c.ASM.SupplyControlConfig == nil {
		log.Info("Config missing, using default parameters for the Supply Control contract")
		c.ASM.SupplyControlConfig = DefaultSupplyControlGenesis
	} else {
		c.ASM.SupplyControlConfig.SetDefaults()
	}
	// Stabilization
	if c.ASM.StabilizationContractConfig == nil {
		log.Info("Config missing, using default parameters for the Stabilization contract")
		c.ASM.StabilizationContractConfig = DefaultStabilizationGenesis
	} else {
		c.ASM.StabilizationContractConfig.SetDefaults()
	}
	// Auctioneer
	if c.ASM.AuctioneerContractConfig == nil {
		log.Info("Config missing, using default parameters for the Auctioneer contract")
		c.ASM.AuctioneerContractConfig = DefaultAuctioneerGenesis
	} else {
		c.ASM.AuctioneerContractConfig.SetDefaults()
	}
	// Inflation controller
	if c.InflationContractConfig == nil {
		log.Info("Config missing, using default parameters for the Inflation Controller contract")
		c.InflationContractConfig = DefaultInflationControllerGenesis
	} else {
		c.InflationContractConfig.SetDefaults()
	}
	// Omission
	if c.OmissionAccountabilityConfig == nil {
		omission := *DefaultOmissionAccountabilityConfig
		// A genesis of an earlier release has no omission accountability section, and its epoch can be shorter than
		// the default look-back window (the epoch has to be longer than delta + look-back window - 1, or the contract
		// divides by zero): the look-back window is shortened to what the epoch allows.
		if c.AutonityContractConfig != nil {
			epoch := c.AutonityContractConfig.EpochPeriod
			if epoch > omission.Delta && epoch <= omission.Delta+omission.LookbackWindow-1 {
				omission.LookbackWindow = epoch - omission.Delta
				log.Warn("The epoch is shorter than the default look-back window of the omission accountability, using a shorter one",
					"epoch", epoch, "lookbackWindow", omission.LookbackWindow)
			}
		}
		c.OmissionAccountabilityConfig = &omission
	}
	return nil
}

// PrepareProtocolContracts checks the genesis parameters of the protocol contracts of a Tendermint chain which depend
// on each other (Autonity 1.1.1): the omission accountability and the provable fault accountability. It expects
// SetDefaults and the preparation of the Autonity contract genesis before.
func (c *ChainConfig) PrepareProtocolContracts() error {
	if c.AutonityContractConfig == nil {
		return errors.New("autonity config section missing in genesis")
	}
	if c.AutonityContractConfig.ClusteringThreshold == 0 {
		return errors.New("clustering threshold must be greater than 0")
	}

	// check that pastPerformanceWeight <= inactivityThreshold
	// This ensures that a validator having 100% inactivity in epoch x and 0% inactivity in epoch x + n
	// will not be considered inactive again at epoch x + n
	if c.OmissionAccountabilityConfig.PastPerformanceWeight > c.OmissionAccountabilityConfig.InactivityThreshold {
		return fmt.Errorf("PastPerformanceWeight is too high. PastPerformanceWeight: %d, InactivityThreshold: %d", c.OmissionAccountabilityConfig.PastPerformanceWeight, c.OmissionAccountabilityConfig.InactivityThreshold)
	}

	delta := c.OmissionAccountabilityConfig.Delta
	lookbackWindow := c.OmissionAccountabilityConfig.LookbackWindow

	if lookbackWindow == 0 {
		return errors.New("LookbackWindow needs to be >=1")
	}

	if delta <= 1 {
		return errors.New("delta needs to be >=2")
	}

	// The equation `epochPeriod > delta+newLookbackWindow-1 always needs to hold to avoid division by 0 in the omission contract
	if c.AutonityContractConfig.EpochPeriod <= delta+lookbackWindow-1 {
		return fmt.Errorf("epoch period cannot be lower or equal than delta+lookbackWindow-1. epoch period: %d, delta: %d, lookback: %d", c.AutonityContractConfig.EpochPeriod, delta, lookbackWindow)
	}

	// provable fault and omission accountability check
	if c.AccountabilityConfig.Range <= c.AccountabilityConfig.Delta || c.AccountabilityConfig.Range <= c.OmissionAccountabilityConfig.Delta {
		return fmt.Errorf("accountability height range cannot be lower or equal than delta or omission delta")
	}

	if c.AccountabilityConfig.Range%4 != 0 {
		return fmt.Errorf("accountability height range must be a multiple of 4")
	}

	return nil
}

// AsmConfig is the genesis of the Autonity Stabilization Mechanism contracts.
type AsmConfig struct {
	ACUContractConfig           *AcuContractGenesis           `json:"acu,omitempty"`
	StabilizationContractConfig *StabilizationContractGenesis `json:"stabilization,omitempty"`
	SupplyControlConfig         *SupplyControlGenesis         `json:"supplyControl,omitempty"`
	AuctioneerContractConfig    *AuctioneerContractGenesis    `json:"auctioneer,omitempty"`
}

// EthashConfig is the consensus engine configs for proof-of-work based sealing.
type EthashConfig struct{}

// String implements the stringer interface, returning the consensus engine details.
func (c EthashConfig) String() string {
	return "ethash"
}

// CliqueConfig is the consensus engine configs for proof-of-authority based sealing.
type CliqueConfig struct {
	Period                 uint64 `json:"period"`                 // Number of seconds between blocks to enforce
	Epoch                  uint64 `json:"epoch"`                  // Epoch length to reset votes and checkpoint
	AllowedFutureBlockTime uint64 `json:"allowedFutureBlockTime"` // Max time (in seconds) from current time allowed for blocks, before they're considered future blocks
}

// String implements the stringer interface, returning the consensus engine details.
func (c CliqueConfig) String() string {
	return fmt.Sprintf("clique(period: %d, epoch: %d)", c.Period, c.Epoch)
}

// SportConfig is the consensus engine configs for Sport based sealing.
type SportConfig struct {
	Epoch         uint64 `json:"epoch"`    // Epoch length to reset votes and checkpoint
	SpeakerPolicy uint64 `json:"policy"`   // The policy for speaker selection
	MinFunds      int64  `json:"minfunds"` // The policy for speaker selection
}

// String implements the stringer interface, returning the consensus engine details.
func (c *SportConfig) String() string {
	return "smilobft"
}

// IstanbulConfig is the consensus engine configs for Istanbul based sealing.
type SportDAOConfig struct {
	Epoch         uint64 `json:"epoch"`    // Epoch length to reset votes and checkpoint
	SpeakerPolicy uint64 `json:"policy"`   // The policy for speaker selection
	MinFunds      int64  `json:"minfunds"` // The policy for speaker selection
}

// String implements the stringer interface, returning the consensus engine details.
func (c *SportDAOConfig) String() string {
	return "smilobftdao"
}

// IstanbulConfig is the consensus engine configs for Istanbul based sealing.
type IstanbulConfig struct {
	Epoch          uint64   `json:"epoch"`  // Epoch length to reset votes and checkpoint
	ProposerPolicy uint64   `json:"policy"` // The policy for proposer selection
	BlockPeriod    uint64   `json:"block-period"`
	RequestTimeout uint64   `json:"request-timeout"`
	Ceil2Nby3Block *big.Int `json:"ceil2Nby3Block,omitempty"` // Number of confirmations required to move from one state to next [2F + 1 to Ceil(2N/3)]
}

// String implements the stringer interface, returning the consensus engine details.
func (c *IstanbulConfig) String() string {
	return "istanbul"
}

// QBFTConfig is the consensus engine config for QBFT (consensus/qbft). The quorum is ceil(2N/3) and the round change
// carries the proof of a prepared block: neither is a setting.
type QBFTConfig struct {
	Epoch          uint64 `json:"epoch"`           // Epoch length to reset votes and checkpoint
	ProposerPolicy uint64 `json:"policy"`          // The policy for proposer selection (0 round robin, 1 sticky)
	BlockPeriod    uint64 `json:"block-period"`    // The minimum time between two blocks, in seconds
	RequestTimeout uint64 `json:"request-timeout"` // The timeout of the first round, in milliseconds

	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/valvote), nil: never
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`
}

// String implements the stringer interface, returning the consensus engine details.
func (c *QBFTConfig) String() string {
	return "qbft"
}

// HotStuffConfig is the consensus engine config for HotStuff (consensus/hotstuff). The quorum is ceil(2N/3).
type HotStuffConfig struct {
	Epoch          uint64 `json:"epoch"`           // Epoch length of the validator votes (0: 30000)
	ProposerPolicy uint64 `json:"policy"`          // The policy for leader selection (0 round robin, 1 sticky)
	BlockPeriod    uint64 `json:"block-period"`    // The minimum time between two blocks, in seconds
	RequestTimeout uint64 `json:"request-timeout"` // The timeout of the first view, in milliseconds

	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/valvote), nil: never
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`

	// BLSBlock is the first block whose certificates are BLS aggregates (consensus/hotstuff/blscert), nil: never. BLSKeys
	// are the keys of the validators of that block.
	BLSBlock *big.Int                  `json:"bls-block,omitempty"`
	BLSKeys  map[common.Address]BLSKey `json:"bls-keys,omitempty"`
}

// String implements the stringer interface, returning the consensus engine details.
func (c *HotStuffConfig) String() string {
	return "hotstuff"
}

// RaftMember is a member of the Raft cluster: the address of its node key. The Raft id of a member is its place in the list, from 1.
type RaftMember = common.Address

// RaftConfig is the consensus engine config for Raft (consensus/raft). Raft is NOT Byzantine fault tolerant: it is for
// one operator who trusts every member. The members are fixed by the genesis.
type RaftConfig struct {
	Members       []RaftMember `json:"members"`        // the addresses of the node keys of the members, at least 3 (or exactly 1)
	BlockPeriod   uint64       `json:"block-period"`   // The minimum time between two blocks, in seconds
	TickMs        uint64       `json:"tick-ms"`        // The length of a Raft tick, in milliseconds (default 200)
	ElectionTicks uint64       `json:"election-ticks"` // The ticks without a leader before a member stands for election (default 10)
}

// Check refuses a config which cannot form a cluster: no member, a duplicate, the zero address, or two members (a
// cluster of two tolerates no failure, so it is worse than one).
func (c *RaftConfig) Check() error {
	if n := len(c.Members); n != 1 && n < 3 {
		return fmt.Errorf("raft: the cluster needs one member or at least three, the genesis has %d", n)
	}
	seen := map[common.Address]bool{}
	for _, m := range c.Members {
		if m == (common.Address{}) {
			return errors.New("raft: a member has the zero address")
		}
		if seen[m] {
			return fmt.Errorf("raft: the member %s is listed twice", m.Hex())
		}
		seen[m] = true
	}
	return nil
}

// String implements the stringer interface, returning the consensus engine details.
func (c *RaftConfig) String() string {
	return "raft"
}

// JolteonConfig is the consensus engine config for Jolteon (consensus/jolteon). The quorum is ceil(2N/3). The validators are
// fixed by the genesis (or change by votes); the leader of the round r is the validator r mod N, or the draw of the leader reputation.
type JolteonConfig struct {
	Validators   []common.Address `json:"validators"`      // the addresses of the node keys of the validators, at least 4 (or exactly 1)
	BlockPeriod  uint64           `json:"block-period"`    // The minimum time between two blocks, in seconds
	RoundTimeout uint64           `json:"round-timeout"`   // The time a round may take on top of the block period, in milliseconds (default 2000)
	Relay        bool             `json:"relay,omitempty"` // The validators pass on what they have checked: for a network whose validators are not all peers of each other
	// BLSKeys are the BLS keys of the validators (consensus/jcert): with them, from the genesis on, the certificates of the chain
	// are BLS aggregates and not lists of signatures. A key and its proof for each validator, and no other. Nil: signatures.
	BLSKeys map[common.Address]BLSKey `json:"bls-keys,omitempty"`
	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/jvals), nil: never. With it the
	// validators change by votes, at the checkpoint of every Epoch blocks, once the checkpoint is committed. Epoch is 0 for the
	// default (30000), else at least 8.
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`
	Epoch              uint64   `json:"epoch,omitempty"`
	// LeaderReputation turns the rotation of the leaders into a draw weighted by who authored a block lately (LeaderReputation). Nil: the rotation.
	LeaderReputation *LeaderReputation `json:"leader-reputation,omitempty"`
}

// Check refuses a config which cannot tolerate a fault (two or three validators) or lists an address twice, and keys of the
// BLS certificates which are not one for each validator.
func (c *JolteonConfig) Check() error {
	if n := len(c.Validators); n != 1 && n < 4 {
		return fmt.Errorf("jolteon: the network needs one validator or at least four, the genesis has %d", n)
	}
	seen := map[common.Address]bool{}
	for _, v := range c.Validators {
		if v == (common.Address{}) {
			return errors.New("jolteon: a validator has the zero address")
		}
		if seen[v] {
			return fmt.Errorf("jolteon: the validator %s is listed twice", v.Hex())
		}
		seen[v] = true
	}
	if err := checkChainedVoting("jolteon", len(c.Validators), c.ValidatorVoteBlock, c.Epoch); err != nil {
		return err
	}
	if err := c.LeaderReputation.Check("jolteon", len(c.Validators)); err != nil {
		return err
	}
	return checkBLSKeys("jolteon", c.Validators, c.BLSKeys)
}

// String implements the stringer interface, returning the consensus engine details.
func (c *JolteonConfig) String() string {
	return "jolteon"
}

// ChainedHotStuffConfig is the consensus engine config for chained HotStuff (consensus/chainedhotstuff). The quorum is
// ceil(2N/3). The validators are fixed by the genesis (or change by votes); the leader of the round r is the validator (r/2) mod N, or the draw of the leader reputation over r/2.
type ChainedHotStuffConfig struct {
	Validators   []common.Address `json:"validators"`      // the addresses of the node keys of the validators, at least 4 (or exactly 1)
	BlockPeriod  uint64           `json:"block-period"`    // The minimum time between two blocks, in seconds
	RoundTimeout uint64           `json:"round-timeout"`   // The time a round may take on top of the block period, in milliseconds (default 2000)
	Relay        bool             `json:"relay,omitempty"` // The validators pass on what they have checked: for a network whose validators are not all peers of each other
	// BLSKeys are the BLS keys of the validators (consensus/jcert): with them, from the genesis on, the certificates of the chain
	// are BLS aggregates and not lists of signatures. A key and its proof for each validator, and no other. Nil: signatures.
	BLSKeys map[common.Address]BLSKey `json:"bls-keys,omitempty"`
	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/jvals), nil: never. With it the
	// validators change by votes, at the checkpoint of every Epoch blocks, once the checkpoint is committed. Epoch is 0 for the
	// default (30000), else at least 8.
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`
	Epoch              uint64   `json:"epoch,omitempty"`
	// LeaderReputation draws the leaders by who authored a block lately (LeaderReputation); a validator leads two rounds in a row as before. Nil: the rotation.
	LeaderReputation *LeaderReputation `json:"leader-reputation,omitempty"`
}

// Check refuses a config which cannot tolerate a fault (two or three validators) or lists an address twice, and keys of the
// BLS certificates which are not one for each validator.
func (c *ChainedHotStuffConfig) Check() error {
	if n := len(c.Validators); n != 1 && n < 4 {
		return fmt.Errorf("chained hotstuff: the network needs one validator or at least four, the genesis has %d", n)
	}
	seen := map[common.Address]bool{}
	for _, v := range c.Validators {
		if v == (common.Address{}) {
			return errors.New("chained hotstuff: a validator has the zero address")
		}
		if seen[v] {
			return fmt.Errorf("chained hotstuff: the validator %s is listed twice", v.Hex())
		}
		seen[v] = true
	}
	if err := checkChainedVoting("chained hotstuff", len(c.Validators), c.ValidatorVoteBlock, c.Epoch); err != nil {
		return err
	}
	if err := c.LeaderReputation.Check("chained hotstuff", len(c.Validators)); err != nil {
		return err
	}
	return checkBLSKeys("chained hotstuff", c.Validators, c.BLSKeys)
}

// String implements the stringer interface, returning the consensus engine details.
func (c *ChainedHotStuffConfig) String() string {
	return "chainedhotstuff"
}

// FastHotStuffConfig is the consensus engine config for FastHotStuff (consensus/fasthotstuff). The quorum is ceil(2N/3). The validators are
// fixed by the genesis; the leader of the round r is the validator r mod N.
type FastHotStuffConfig struct {
	Validators   []common.Address `json:"validators"`      // the addresses of the node keys of the validators, at least 4 (or exactly 1)
	BlockPeriod  uint64           `json:"block-period"`    // The minimum time between two blocks, in seconds
	RoundTimeout uint64           `json:"round-timeout"`   // The time a round may take on top of the block period, in milliseconds (default 2000)
	Relay        bool             `json:"relay,omitempty"` // The validators pass on what they have checked: for a network whose validators are not all peers of each other
	// BLSKeys are the BLS keys of the validators (consensus/jcert): with them, from the genesis on, the certificates of the chain
	// (the QC and the AggQC) are BLS aggregates and not lists of signatures. A key and its proof for each validator, and no other.
	// Nil: signatures.
	BLSKeys map[common.Address]BLSKey `json:"bls-keys,omitempty"`
	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/jvals), nil: never. With it the
	// validators change by votes, at the checkpoint of every Epoch blocks, once the checkpoint is committed. Epoch is 0 for the
	// default (30000), else at least 8.
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`
	Epoch              uint64   `json:"epoch,omitempty"`
	// LeaderReputation turns the rotation of the leaders into a schedule weighted by who authored a block lately (LeaderReputation). Nil: the rotation.
	LeaderReputation *LeaderReputation `json:"leader-reputation,omitempty"`
}

// Check refuses a config which cannot tolerate a fault (two or three validators) or lists an address twice, and keys of the
// BLS certificates which are not one for each validator.
func (c *FastHotStuffConfig) Check() error {
	if n := len(c.Validators); n != 1 && n < 4 {
		return fmt.Errorf("fasthotstuff: the network needs one validator or at least four, the genesis has %d", n)
	}
	seen := map[common.Address]bool{}
	for _, v := range c.Validators {
		if v == (common.Address{}) {
			return errors.New("fasthotstuff: a validator has the zero address")
		}
		if seen[v] {
			return fmt.Errorf("fasthotstuff: the validator %s is listed twice", v.Hex())
		}
		seen[v] = true
	}
	if err := checkChainedVoting("fasthotstuff", len(c.Validators), c.ValidatorVoteBlock, c.Epoch); err != nil {
		return err
	}
	if err := c.LeaderReputation.Check("fasthotstuff", len(c.Validators)); err != nil {
		return err
	}
	return checkBLSKeys("fasthotstuff", c.Validators, c.BLSKeys)
}

// String implements the stringer interface, returning the consensus engine details.
func (c *FastHotStuffConfig) String() string {
	return "fasthotstuff"
}

// PoWConfig is the consensus engine config for proof of work (consensus/ethash, the real engine: it checks the seal of
// every header). It is the key `pow` of the genesis, and not `ethash`: the built-in chain configs carry an empty
// `ethash` section which is not an engine. A chain of proof of work is an Ethereum chain: it needs `noSmiloPay` (the
// fees and the accounts of Ethereum) and has no `isSmilo` (CheckPoW).
type PoWConfig struct {
	// ECIP1099Block is the fork block of Etchash (ECIP-1099, "Calibrate Epoch Duration", Ethereum Classic): from it on an
	// epoch of the DAG has 60000 blocks instead of 30000. Nil is Ethash, which has 30000 for ever.
	ECIP1099Block *big.Int `json:"ecip1099Block,omitempty"`
	// Classic is the rule set of Ethereum Classic (ClassicConfig). Nil is an Ethereum chain of proof of work.
	Classic *ClassicConfig `json:"classic,omitempty"`
}

// ForkBlock is the fork block of Etchash as the number the engine takes, or nil.
func (c *PoWConfig) ForkBlock() *uint64 {
	if c == nil || c.ECIP1099Block == nil {
		return nil
	}
	n := c.ECIP1099Block.Uint64()
	return &n
}

// String implements the stringer interface, returning the consensus engine details.
func (c *PoWConfig) String() string {
	if c.ECIP1099Block != nil {
		return "pow (etchash)"
	}
	return "pow (ethash)"
}

// EthereumChainID is the chain ID of Ethereum. The V of an EIP-155 legacy transaction of it is 37 or 38, which is the V
// of a private transaction of a Smilo chain, so a chain with this ID has no private transactions (#297).
const EthereumChainID = 1

// CheckChainID refuses a Smilo chain with the chain ID of Ethereum: its public legacy transactions have the V of a private
// one, and the sender of every one of them would be another account.
func (c *ChainConfig) CheckChainID() error {
	if c.IsSmilo && c.ChainID != nil && c.ChainID.IsUint64() && c.ChainID.Uint64() == EthereumChainID {
		return errors.New("isSmilo: chain ID 1 is the one of Ethereum, and the V of its transactions (37 and 38) is the V of a private transaction: use another chain ID, or make it an Ethereum chain: \"noSmiloPay\": true, or \"isSmilo\": false")
	}
	return nil
}

// CheckPoW refuses a chain of proof of work which is not an Ethereum chain: with SmiloPay the miner gets no fee and the
// fees of the transactions are paid in a currency the proof of work does not mint; with isSmilo the old shim skipped
// the checks of the headers.
func (c *ChainConfig) CheckPoW() error {
	if c.PoW == nil {
		return nil
	}
	if !c.NoSmiloPay {
		return errors.New("pow: a chain of proof of work needs \"noSmiloPay\": true (the fees and the accounts of Ethereum)")
	}
	if c.IsSmilo {
		return errors.New("pow: a chain of proof of work has no \"isSmilo\"")
	}
	if fork := c.PoW.ECIP1099Block; fork != nil {
		if fork.Sign() < 0 || !fork.IsUint64() {
			return errors.New("pow: ecip1099Block is negative or does not fit in 64 bits")
		}
		// the epoch of the dataset must begin at the fork block, or the epoch the engine predicts for the next blocks is another one
		if fork.Uint64()%60000 != 0 {
			return errors.New("pow: ecip1099Block must be a multiple of 60000 (the new epoch length): the fork block is the start of an epoch")
		}
	}
	return c.checkClassic()
}

// MonadBFTConfig is the consensus engine config for MonadBFT (consensus/monadbft). The quorum is ceil(2N/3); the leader of the
// view v is the validator v mod N; at least four validators (two consecutive views have different leaders).
type MonadBFTConfig struct {
	Validators   []common.Address `json:"validators"`      // the addresses of the node keys of the validators
	BlockPeriod  uint64           `json:"block-period"`    // The minimum time between two blocks, in seconds
	RoundTimeout uint64           `json:"round-timeout"`   // The time a view may take on top of the block period, in milliseconds (default 2000)
	Relay        bool             `json:"relay,omitempty"` // The validators pass on what they have checked: for a network whose validators are not all peers of each other
	// BLSKeys are the BLS keys of the validators (consensus/monadcert): with them, from the genesis on, the certificates of the chain
	// (the QC, the NEC and the TC) are BLS aggregates and not lists of signatures. A key and its proof for each validator, and no
	// other. Nil: signatures.
	BLSKeys map[common.Address]BLSKey `json:"bls-keys,omitempty"`
	// ValidatorVoteBlock is the first block whose header may carry a validator vote (consensus/jvals), nil: never. With it the
	// validators change by votes, at the checkpoint of every Epoch blocks, once the checkpoint is committed. Epoch is 0 for the
	// default (30000), else at least 8.
	ValidatorVoteBlock *big.Int `json:"validator-vote-block,omitempty"`
	Epoch              uint64   `json:"epoch,omitempty"`
	// LeaderReputation turns the rotation of the leaders into a schedule weighted by who authored a block lately (LeaderReputation). Nil: the rotation.
	LeaderReputation *LeaderReputation `json:"leader-reputation,omitempty"`
}

// Check refuses a config which cannot tolerate a fault or lists an address twice, and keys of the BLS certificates which are not one
// for each validator.
func (c *MonadBFTConfig) Check() error {
	if len(c.Validators) < 4 {
		return fmt.Errorf("monadbft: the network needs at least four validators, the genesis has %d", len(c.Validators))
	}
	seen := map[common.Address]bool{}
	for _, v := range c.Validators {
		if v == (common.Address{}) {
			return errors.New("monadbft: a validator has the zero address")
		}
		if seen[v] {
			return fmt.Errorf("monadbft: the validator %s is listed twice", v.Hex())
		}
		seen[v] = true
	}
	if err := checkChainedVoting("monadbft", len(c.Validators), c.ValidatorVoteBlock, c.Epoch); err != nil {
		return err
	}
	if err := c.LeaderReputation.Check("monadbft", len(c.Validators)); err != nil {
		return err
	}
	return checkBLSKeys("monadbft", c.Validators, c.BLSKeys)
}

// String implements the stringer interface, returning the consensus engine details.
func (c *MonadBFTConfig) String() string {
	return "monadbft"
}

// MinSilentSample is the least min-sample of a chain which fines silent keys: a key is silent if it is absent from more than half of the
// proofs of the blocks it was seated for, and the proposer of a block chooses the precommits of its proof, so a verdict on a sample of a few
// blocks would be the verdict of a few proposers.
const MinSilentSample = 8

// ZBFTConfig is the consensus engine config for ZBFT (consensus/zbft, issue 252): the Tendermint algorithm with native
// staking in seats of the native coin (no Autonity contract, no operator key, no mint). The stakers of the genesis make the
// first committee; later stakers bond with a transaction to the staking account (params.ZBFTStakingAddress).
type ZBFTConfig struct {
	BlockPeriod    uint64 `json:"block-period"`    // The least time between two blocks, in seconds (default 1)
	RequestTimeout uint64 `json:"request-timeout"` // Not used by the core yet (the timeouts of the round are the ones of Tendermint)
	EpochPeriod    uint64 `json:"epoch-period"`    // The number of blocks of an epoch (default 1800)
	// Transport is how the consensus messages travel. There is one: "engine" (the `zbft` capability of the eth p2p server: to the
	// committee peers found by address; a chain keeps no enode of a staker). The key may be left out; any other value is refused (the
	// "acn" transport, with the enodes in the staking state, was removed).
	Transport string `json:"transport,omitempty"`

	SeatSize         *big.Int `json:"seat-size"`          // the coin of one seat, in wei
	UnbondingPeriod  uint64   `json:"unbonding-period"`   // the blocks between an unbond and the release of its coin
	MaxCommitteeSize uint64   `json:"max-committee-size"` // at most this many stakers are in the committee (default 100)
	// TermLength is the blocks of a term, a multiple of the epoch period; 0: no terms (the committee is made of the stakers, with
	// the keys they bonded with). With terms each seat has a key registered for the term (consensus/zbft/staking/termkeys.go) and the
	// committee is made of these keys, one vote each. TermFreeze is how many blocks before a term the registration of its keys
	// closes (default two epochs).
	TermLength uint64 `json:"term-length,omitempty"`
	TermFreeze uint64 `json:"term-freeze,omitempty"`
	// Lottery turns on the lottery of the proposer (consensus/zbft/core/lottery.go): each member of the committee has a VRF ticket for
	// each round, and the members whose ticket is below the threshold propose next to the proposer of the round (who is always
	// allowed, so a round is never without a proposal); the members prevote the proposal with the smallest ticket. Nobody knows who
	// can propose before the parent block exists, so the proposer cannot be attacked ahead. Needs terms (the seal key is the key of
	// the VRF). LotteryWinners is the number of members who win in expectation (default 2), LotteryWindowMS how long a member waits
	// for other proposals after the first one (default 200).
	// The penalties, in basis points of the stake of the staker (seats and unbonding queue): SlashEquivocationBps for a proof of
	// two signed statements of a key for the same height and round (default 1000), SlashRevealBps for each missed reveal of the
	// beacon (default 10). ReporterShareBps is the share of an equivocation penalty which is the reward of the reporter (default
	// 1000), paid from the penalty when it is burned, or at once from the fees of the term of the guilty key on a chain which sets the fees aside (reward-share-bps). JailTerms is how many terms a guilty staker is out of the committee (default 2).
	SlashEquivocationBps uint64 `json:"slash-equivocation-bps,omitempty"`
	// SlashCorrelationBps is added to the penalty of an equivocation for each other key of the same term which is proved guilty (default
	// 100), in whichever order they are reported: a cartel which signs two things with many keys pays more for each than one key which
	// slips, and the penalty is at most the whole stake. With N guilty keys (up to 64 of a term count) a staker owes about
	// SlashEquivocationBps + (N-1) * SlashCorrelationBps of the stake it had when its key was reported.
	SlashCorrelationBps uint64 `json:"slash-correlation-bps,omitempty"`
	SlashRevealBps      uint64 `json:"slash-reveal-bps,omitempty"`
	ReporterShareBps    uint64 `json:"reporter-share-bps,omitempty"`
	JailTerms           uint64 `json:"jail-terms,omitempty"`

	// The rewards for the keys of a term (they need terms; all 0 means off, and then the chain is what it was without them).
	// RewardShareBps is the part of the fees of each block which is set aside for the keys of the term and shared at its end between
	// the keys which were active. SilentBps is the penalty, in basis points of the coin of one seat, which a staker owes for each of
	// its keys which was silent. A key is judged only if it was measured in at least MinSample blocks: silent when it did not
	// precommit in more than half of them, active otherwise.
	RewardShareBps uint64 `json:"reward-share-bps,omitempty"`
	SilentBps      uint64 `json:"silent-bps,omitempty"`
	MinSample      uint64 `json:"min-sample,omitempty"`
	// SlashRuleBps is the penalty, in basis points of the stake of the staker, of a key which broke one of the rules of the paper
	// "The latest gossip on BFT consensus" (PN, PO, PVN, PVO, PVO12, C, C1): by a proof of the fault, or by an accusation which was not
	// answered within InnocenceWindow blocks by a proof of innocence (0: the rules are not enforced, operation 0x06 is refused).
	// AccountabilityRange is how many blocks back a message can be accused (default 128, at most 256: the chain keeps the hashes of 256
	// blocks), AccountabilityDelta how many blocks old it has to be (default 10). They need terms.
	SlashRuleBps        uint64 `json:"slash-rule-bps,omitempty"`
	InnocenceWindow     uint64 `json:"innocence-window,omitempty"`
	AccountabilityRange uint64 `json:"accountability-range,omitempty"`
	AccountabilityDelta uint64 `json:"accountability-delta,omitempty"`

	// Oracle is the price oracle of the chain (zbft_oracle.go); nil: none.
	Oracle *ZBFTOracleConfig `json:"oracle,omitempty"`

	Lottery         bool   `json:"lottery,omitempty"`
	LotteryWinners  uint64 `json:"lottery-winners,omitempty"`
	LotteryWindowMS uint64 `json:"lottery-window-ms,omitempty"`

	// RecoveryForks are the social recovery of a chain whose committee cannot make blocks (more than a third of it is gone for good):
	// the operators agree on the block right after the highest head of the nodes which are alive and put a fork in the config of all the nodes, with the members
	// which are alive. From that height to the end of its epoch the committee is the one of the fork, and the stakers it lists are
	// jailed (they are out of the draw of the next epochs). Needs terms. A recovery changes what the chain replays to: it is a hard fork.
	RecoveryForks []ZBFTRecoveryFork `json:"recovery-forks,omitempty"`

	// Stakers are the stakers of the genesis block. Their coin is the balance of the staking account of the genesis (seats x
	// seat size, taken from nothing: it is the initial stake), so the alloc of the genesis must not give coin to it.
	Stakers []ZBFTStaker `json:"stakers"`

	// StageB makes the chain stage B (zbft_stageb.go); nil: stage A.
	StageB *ZBFTStageB `json:"stage-b,omitempty"`
}

// ZBFTRecoveryFork replaces the committee from its Block to the end of the epoch which holds it, and jails the stakers it lists.
type ZBFTRecoveryFork struct {
	Block   uint64               `json:"block"`
	Members []ZBFTRecoveryMember `json:"members"` // one, or at least four
	Eject   []common.Address     `json:"eject,omitempty"`
	// Keys (stage B only) are the keys the fork names for the term of the first block after it, and which are its keys for every later
	// epoch of it (the committee is drawn from them): one, or at least four. Empty: the members (a fork inside a term, whose members are
	// keys of that term). A fork at the end of a term (the stop of a refused rotation) needs them: its members are keys of the term which
	// ends, and the committee of the term which starts is made of other keys.
	Keys []ZBFTRecoveryMember `json:"keys,omitempty"`
}

// ZBFTRecoveryMember is a member of the committee of a recovery: the seal address of its term key and its BLS key (48 bytes).
type ZBFTRecoveryMember struct {
	Address      common.Address `json:"address"`
	ConsensusKey hexutil.Bytes  `json:"consensusKey"`
}

// RecoveryAt is the recovery fork which holds the committee of a height: the last fork whose block is above the first block of the epoch
// (epochBlock is the last block of the epoch before) and not above the height. nil if there is none.
func (c *ZBFTConfig) RecoveryAt(height, epochBlock uint64) *ZBFTRecoveryFork {
	if c == nil {
		return nil
	}
	var found *ZBFTRecoveryFork
	for i := range c.RecoveryForks {
		f := &c.RecoveryForks[i]
		if f.Block > epochBlock && f.Block <= height {
			found = f
		}
	}
	return found
}

// RecoveryAtBlock is the fork which starts at the block, if any.
func (c *ZBFTConfig) RecoveryAtBlock(block uint64) *ZBFTRecoveryFork {
	if c == nil {
		return nil
	}
	for i := range c.RecoveryForks {
		if c.RecoveryForks[i].Block == block {
			return &c.RecoveryForks[i]
		}
	}
	return nil
}

// ZBFTTermKey is a key of a term, with its proofs (consensus/zbft/staking.TermKeyMessage).
type ZBFTTermKey struct {
	Seal    common.Address `json:"seal"`
	BLS     hexutil.Bytes  `json:"bls"`
	POP     hexutil.Bytes  `json:"pop"`
	SealSig hexutil.Bytes  `json:"sealSig"`
}

// ZBFTStaker is a staker of the genesis.
type ZBFTStaker struct {
	Address      common.Address `json:"address"`
	Seats        uint64         `json:"seats"`
	ConsensusKey hexutil.Bytes  `json:"consensusKey"` // the public key of the BLS consensus key, 48 bytes
	POP          hexutil.Bytes  `json:"pop"`          // the proof of possession of the key, 96 bytes (consensus/zbft/staking.POPMessage)
	// TermKeys are the keys of the term 0 of the staker when the chain has terms (at least one, at most its seats).
	TermKeys []ZBFTTermKey `json:"termKeys,omitempty"`
}

// DefaultZBFTMaxCommitteeSize is the size of the committee when the config has none.
const DefaultZBFTMaxCommitteeSize = 100

// Check refuses a config which cannot tolerate a fault (two or three stakers), lists an address or a key twice, has no seat
// size, or has a staker with a key or a proof of the wrong size. The proofs and the enodes are checked by the genesis builder.
// Slashing are the penalties of the chain with the defaults: equivocation, missed reveal, reporter share (basis points) and jail terms.
func (c *ZBFTConfig) Slashing() (equivocation, reveal, reporter, jailTerms uint64) {
	equivocation, reveal, reporter, jailTerms = c.SlashEquivocationBps, c.SlashRevealBps, c.ReporterShareBps, c.JailTerms
	if equivocation == 0 {
		equivocation = 1000
	}
	if reveal == 0 {
		reveal = 10
	}
	if reporter == 0 {
		reporter = 1000
	}
	if jailTerms == 0 {
		jailTerms = 2
	}
	return
}

// The defaults of the accountability of the rules, and the limits.
const (
	DefaultInnocenceWindow     = 120
	DefaultAccountabilityRange = 128
	DefaultAccountabilityDelta = 10
	MaxAccountabilityRange     = 256
)

// Accountability is the innocence window, the range and the delta of the accountability of the rules, with their defaults.
func (c *ZBFTConfig) Accountability() (window, rng, delta uint64) {
	window, rng, delta = c.InnocenceWindow, c.AccountabilityRange, c.AccountabilityDelta
	if window == 0 {
		window = DefaultInnocenceWindow
	}
	if rng == 0 {
		rng = DefaultAccountabilityRange
	}
	if delta == 0 {
		delta = DefaultAccountabilityDelta
	}
	return
}

// RulesOn says whether the rules of the paper are enforced (slash-rule-bps).
func (c *ZBFTConfig) RulesOn() bool { return c.SlashRuleBps > 0 && c.TermLength > 0 }

// CorrelationBps is SlashCorrelationBps with its default (100).
func (c *ZBFTConfig) CorrelationBps() uint64 {
	if c.SlashCorrelationBps == 0 {
		return 100
	}
	return c.SlashCorrelationBps
}

// LotteryParams are the expected number of winners of the lottery of a round and the window of the collection, with the defaults.
func (c *ZBFTConfig) LotteryParams() (winners uint64, windowMS uint64) {
	winners, windowMS = c.LotteryWinners, c.LotteryWindowMS
	if winners == 0 {
		winners = 2
	}
	if windowMS == 0 {
		windowMS = 200
	}
	return
}

func (c *ZBFTConfig) Check() error {
	if c.SlashEquivocationBps > 10000 || c.SlashRevealBps > 10000 || c.ReporterShareBps > 10000 || c.SlashCorrelationBps > 10000 {
		return fmt.Errorf("zbft: a penalty or a share is above 100%% (10000 basis points)")
	}
	if c.RewardShareBps > 10000 || c.SilentBps > 10000 {
		return fmt.Errorf("zbft: the reward share or the penalty of a silent key is above 100%% (10000 basis points)")
	}
	if (c.RewardShareBps > 0 || c.SilentBps > 0 || c.MinSample > 0) && c.TermLength == 0 {
		return fmt.Errorf("zbft: the rewards and the penalty of silent keys need terms (term-length): they are for the keys of a term")
	}
	if c.RewardShareBps > 0 && c.ReporterShareBps >= 10000 {
		return fmt.Errorf("zbft: with the fees set aside (reward-share-bps) the reporter of an equivocation is paid from them: reporter-share-bps must be below 100%% (10000 basis points), so that the share is always less than the penalty it is a share of")
	}
	if c.SlashRuleBps > 10000 {
		return fmt.Errorf("zbft: slash-rule-bps is above 100%% (10000 basis points)")
	}
	if (c.SlashRuleBps > 0 || c.InnocenceWindow > 0 || c.AccountabilityRange > 0 || c.AccountabilityDelta > 0) && c.TermLength == 0 {
		return fmt.Errorf("zbft: the accountability of the rules needs terms (term-length): its proofs are against the keys of a term")
	}
	if (c.InnocenceWindow > 0 || c.AccountabilityRange > 0 || c.AccountabilityDelta > 0) && c.SlashRuleBps == 0 {
		return fmt.Errorf("zbft: innocence-window, accountability-range and accountability-delta are for slash-rule-bps: it is 0")
	}
	if c.SlashRuleBps > 0 {
		window, rng, delta := c.Accountability()
		if rng > MaxAccountabilityRange {
			return fmt.Errorf("zbft: accountability-range %d is above %d: the chain keeps the hashes of the last 256 blocks", rng, MaxAccountabilityRange)
		}
		// a message is accused when it is at least delta old and not older than three quarters of the range
		if delta+2 >= rng-rng/4 {
			return fmt.Errorf("zbft: accountability-delta %d leaves no room in accountability-range %d", delta, rng)
		}
		if c.MaxCommittee() > 1024 {
			return fmt.Errorf("zbft: max-committee-size %d is above 1024: a proof of the rules names the committee, 1024 seats at most", c.MaxCommittee())
		}
		if window >= c.UnbondingPeriod {
			return fmt.Errorf("zbft: innocence-window %d is not shorter than the unbonding period %d: the stake of the accused must be held until the window ends", window, c.UnbondingPeriod)
		}
	}
	if c.Oracle != nil {
		if err := c.Oracle.Check(c); err != nil {
			return err
		}
	}
	if c.SilentBps > 0 && c.MinSample < MinSilentSample {
		return fmt.Errorf("zbft: a penalty for silent keys (silent-bps) needs min-sample of at least %d blocks: the proofs are made by the proposers, and a verdict on a block or two would be theirs", MinSilentSample)
	}
	if c.Lottery && c.TermLength == 0 {
		return fmt.Errorf("zbft: the lottery needs terms (term-length): its key is the seal key of the term")
	}
	if c.TermLength > 0 {
		period := c.EpochPeriod
		if period == 0 {
			period = 1800
		}
		if c.TermLength%period != 0 {
			return fmt.Errorf("zbft: term-length %d is not a multiple of the epoch period %d", c.TermLength, period)
		}
		// The seed of the first epoch E of a term is made from the reveals of the epoch E-2 and known at its end: the keys must be closed
		// before the first reveal of that epoch is made, or a registrant could grind its keys against the seed (it is two epochs).
		if c.TermFreezeBlocks() < 2*period {
			return fmt.Errorf("zbft: term-freeze %d is shorter than two epochs (%d): the registration must close before the reveals which make the seed of the term", c.TermFreezeBlocks(), 2*period)
		}
		if c.TermFreezeBlocks() >= c.TermLength {
			return fmt.Errorf("zbft: term-freeze %d is not shorter than the term %d", c.TermFreezeBlocks(), c.TermLength)
		}
	} else if c.TermFreeze != 0 {
		return errors.New("zbft: term-freeze without term-length")
	}
	if len(c.RecoveryForks) > 0 {
		if !c.Terms() {
			return errors.New("zbft: recovery-forks need terms")
		}
		last := uint64(0)
		for i, f := range c.RecoveryForks {
			if f.Block < 2 || f.Block <= last {
				return fmt.Errorf("zbft: recovery fork %d: the blocks must be above 1 (a fork at the first block is a new genesis) and ascending", i)
			}
			last = f.Block
			if n := len(f.Members); n != 1 && n < 4 {
				return fmt.Errorf("zbft: recovery fork %d has %d members, a BFT network needs one or at least four", i, n)
			}
			seen := map[common.Address]bool{}
			keys := map[string]bool{}
			for _, m := range f.Members {
				if m.Address == (common.Address{}) || seen[m.Address] {
					return fmt.Errorf("zbft: recovery fork %d lists the address %s twice or the zero address", i, m.Address.Hex())
				}
				seen[m.Address] = true
				if len(m.ConsensusKey) != 48 || keys[string(m.ConsensusKey)] {
					return fmt.Errorf("zbft: recovery fork %d: the key of %s is not 48 bytes or is used twice", i, m.Address.Hex())
				}
				if _, err := blst.PublicKeyFromBytes(m.ConsensusKey); err != nil {
					return fmt.Errorf("zbft: recovery fork %d: the key of %s is not a BLS public key: %w", i, m.Address.Hex(), err)
				}
				keys[string(m.ConsensusKey)] = true
			}
			if len(f.Keys) > 0 {
				if c.StageB == nil {
					return fmt.Errorf("zbft: recovery fork %d has keys: they are stage B (a stage A fork names members and ejects stakers)", i)
				}
				if n := len(f.Keys); n != 1 && n < 4 {
					return fmt.Errorf("zbft: recovery fork %d has %d keys, a BFT network needs one or at least four", i, n)
				}
				for _, m := range f.Keys {
					if m.Address == (common.Address{}) || seen[m.Address] {
						return fmt.Errorf("zbft: recovery fork %d lists the address %s twice (members and keys are different keys) or the zero address", i, m.Address.Hex())
					}
					seen[m.Address] = true
					if len(m.ConsensusKey) != 48 || keys[string(m.ConsensusKey)] {
						return fmt.Errorf("zbft: recovery fork %d: the key of %s is not 48 bytes or is used twice", i, m.Address.Hex())
					}
					if _, err := blst.PublicKeyFromBytes(m.ConsensusKey); err != nil {
						return fmt.Errorf("zbft: recovery fork %d: the key of %s is not a BLS public key: %w", i, m.Address.Hex(), err)
					}
					keys[string(m.ConsensusKey)] = true
				}
			}
		}
	}
	if c.Transport != "" && c.Transport != "engine" {
		return fmt.Errorf("zbft: transport %q is not engine (the acn transport was removed: the chain keeps no enode of a staker)", c.Transport)
	}
	if c.SeatSize == nil || c.SeatSize.Sign() <= 0 {
		return errors.New("zbft: seat-size is needed (the coin of one seat, in wei)")
	}
	if c.StageB != nil {
		return c.checkStageB()
	}
	if n := len(c.Stakers); n != 1 && n < 4 {
		return fmt.Errorf("zbft: the genesis needs one staker or at least four, it has %d", n)
	}
	addrs := map[common.Address]bool{}
	keys := map[string]bool{}
	sealKeys := map[common.Address]bool{}
	for i, m := range c.Stakers {
		if m.Address == (common.Address{}) {
			return fmt.Errorf("zbft: the staker %d has the zero address", i)
		}
		if addrs[m.Address] {
			return fmt.Errorf("zbft: the address %s is listed twice", m.Address.Hex())
		}
		addrs[m.Address] = true
		if m.Seats == 0 {
			return fmt.Errorf("zbft: the staker %s has no seats", m.Address.Hex())
		}
		if len(m.ConsensusKey) != 48 {
			return fmt.Errorf("zbft: the consensus key of %s is %d bytes, a BLS public key has 48", m.Address.Hex(), len(m.ConsensusKey))
		}
		if len(m.POP) != 96 {
			return fmt.Errorf("zbft: the proof of possession of %s is %d bytes, it has 96", m.Address.Hex(), len(m.POP))
		}
		if keys[string(m.ConsensusKey)] {
			return fmt.Errorf("zbft: the consensus key of %s is used twice", m.Address.Hex())
		}
		keys[string(m.ConsensusKey)] = true
		if c.Terms() {
			if len(m.TermKeys) == 0 || uint64(len(m.TermKeys)) > m.Seats {
				return fmt.Errorf("zbft: the staker %s has %d term keys for %d seats: at least one, at most its seats", m.Address.Hex(), len(m.TermKeys), m.Seats)
			}
			for _, k := range m.TermKeys {
				if len(k.BLS) != 48 || len(k.POP) != 96 || len(k.SealSig) != 65 {
					return fmt.Errorf("zbft: a term key of %s has a wrong size (bls 48, pop 96, sealSig 65)", m.Address.Hex())
				}
				if sealKeys[k.Seal] || keys[string(k.BLS)] {
					return fmt.Errorf("zbft: a term key of %s is used twice", m.Address.Hex())
				}
				sealKeys[k.Seal] = true
				keys[string(k.BLS)] = true
			}
		} else if len(m.TermKeys) != 0 {
			return fmt.Errorf("zbft: the staker %s has term keys but the chain has no terms (term-length)", m.Address.Hex())
		}
	}
	return nil
}

// Terms says whether the chain has terms with keys of their own.
func (c *ZBFTConfig) Terms() bool { return c != nil && c.TermLength > 0 }

// EpochPeriodBlocks is the blocks of an epoch, with the default.
func (c *ZBFTConfig) EpochPeriodBlocks() uint64 {
	if c.EpochPeriod == 0 {
		return 1800
	}
	return c.EpochPeriod
}

// TermFreezeBlocks is how many blocks before a term the registration of its keys closes.
func (c *ZBFTConfig) TermFreezeBlocks() uint64 {
	if c.TermFreeze != 0 {
		return c.TermFreeze
	}
	period := c.EpochPeriod
	if period == 0 {
		period = 1800
	}
	return 2 * period
}

// MaxCommittee is the size of the committee, with the default.
func (c *ZBFTConfig) MaxCommittee() int {
	if c.MaxCommitteeSize == 0 {
		return DefaultZBFTMaxCommitteeSize
	}
	return int(c.MaxCommitteeSize)
}

// CheckZBFT refuses a chain which cannot pay the tip of a transaction to the miner (isGasRefunded) and a chain which has
// the contracts of Tendermint next to the native staking.
func (c *ChainConfig) CheckZBFT() error {
	if c.ZBFT == nil {
		return nil
	}
	if err := c.ZBFT.Check(); err != nil {
		return err
	}
	if c.IsGasRefunded {
		return errors.New("zbft: isGasRefunded must be false: with it the tip of a transaction goes back to its sender and nothing is left to pay (rewards are the fees)")
	}
	if c.Tendermint != nil || c.AutonityContractConfig != nil {
		return errors.New("zbft: a ZBFT chain has no Autonity contract")
	}
	return nil
}

// String implements the stringer interface, returning the consensus engine details.
func (c *ZBFTConfig) String() string {
	return "zbft"
}

// TendermintConfig is the consensus engine configs for Tendermint based sealing.
type TendermintConfig struct {
	Epoch          uint64 `json:"epoch"`  // Epoch length to reset votes and checkpoint
	ProposerPolicy uint64 `json:"policy"` // The policy for proposer selection
	BlockPeriod    uint64 `json:"block-period"`
	RequestTimeout uint64 `json:"request-timeout"`
}

// String implements the stringer interface, returning the consensus engine details.
func (c *TendermintConfig) String() string {
	return "tendermint"
}

// String implements the fmt.Stringer interface.
func (c *ChainConfig) String() string {
	var engine interface{}
	switch {
	case c.Sport != nil:
		engine = c.Sport
	case c.Ethash != nil:
		engine = c.Ethash
	case c.Clique != nil:
		engine = c.Clique
	case c.Istanbul != nil:
		engine = c.Istanbul
	case c.QBFT != nil:
		engine = c.QBFT
	case c.HotStuff != nil:
		engine = c.HotStuff
	case c.Raft != nil:
		engine = c.Raft
	case c.Jolteon != nil:
		engine = c.Jolteon
	case c.ChainedHotStuff != nil:
		engine = c.ChainedHotStuff
	case c.MonadBFT != nil:
		engine = c.MonadBFT
	case c.FastHotStuff != nil:
		engine = c.FastHotStuff
	case c.ZBFT != nil:
		engine = c.ZBFT
	case c.PoW != nil:
		engine = c.PoW
	case c.SportDAO != nil:
		engine = c.SportDAO
	case c.Tendermint != nil:
		engine = c.Tendermint
	default:
		engine = "unknown"
	}
	return fmt.Sprintf("{ChainID: %v Homestead: %v DAO: %v DAOSupport: %v EIP150: %v EIP155: %v EIP158: %v Byzantium: %v Constantinople: %v Petersburg: %v Istanbul: %v, Muir Glacier: %v, Berlin: %v, London: %v, IsSmilo: %v, IsGas: %v, IsGasRefunded: %v, MinFunds: %v, Engine: %v}",
		c.ChainID,
		c.HomesteadBlock,
		c.DAOForkBlock,
		c.DAOForkSupport,
		c.EIP150Block,
		c.EIP155Block,
		c.EIP158Block,
		c.ByzantiumBlock,
		c.ConstantinopleBlock,
		c.PetersburgBlock,
		c.IstanbulBlock,
		c.MuirGlacierBlock,
		c.BerlinBlock,
		c.LondonBlock,
		c.IsSmilo,
		c.IsGas,
		c.IsGasRefunded,
		c.RequiredMinFunds,
		engine,
	)
}

// Quorum - validate code size and transaction size limit
func (c *ChainConfig) IsValid() error {

	if c.CustomTransactionSizeLimit < 32 || c.CustomTransactionSizeLimit > 128 {
		return errors.New("Genesis transaction size limit must be between 32 and 128")
	}

	if c.MaxCodeSize != 0 && (c.MaxCodeSize < 24 || c.MaxCodeSize > 128) {
		return errors.New("Genesis max code size must be between 24 and 128")
	}

	return nil
}

// BlobConfig specifies the target and max blobs per block for the associated fork.
type BlobConfig struct {
	Target         int    `json:"target"`
	Max            int    `json:"max"`
	UpdateFraction uint64 `json:"baseFeeUpdateFraction"`
}

// BlobScheduleConfig determines target and max number of blobs allow per fork.
type BlobScheduleConfig struct {
	Cancun *BlobConfig `json:"cancun,omitempty"`
	Prague *BlobConfig `json:"prague,omitempty"`
}

var (
	// DefaultCancunBlobConfig is the default blob configuration for the Cancun fork.
	DefaultCancunBlobConfig = &BlobConfig{
		Target:         3,
		Max:            6,
		UpdateFraction: 3338477,
	}
	// DefaultPragueBlobConfig is the default blob configuration for the Prague fork (EIP-7691).
	DefaultPragueBlobConfig = &BlobConfig{
		Target:         6,
		Max:            9,
		UpdateFraction: 5007716,
	}
	// DefaultBlobSchedule is the latest configured blob schedule for Ethereum mainnet.
	DefaultBlobSchedule = &BlobScheduleConfig{
		Cancun: DefaultCancunBlobConfig,
		Prague: DefaultPragueBlobConfig,
	}
)

// IsHomestead returns whether num is either equal to the homestead block or greater.
func (c *ChainConfig) IsHomestead(num *big.Int) bool {
	return isForked(c.HomesteadBlock, num)
}

// IsDAOFork returns whether num is either equal to the DAO fork block or greater.
func (c *ChainConfig) IsDAOFork(num *big.Int) bool {
	return isForked(c.DAOForkBlock, num)
}

// IsEIP150 returns whether num is either equal to the EIP150 fork block or greater.
func (c *ChainConfig) IsEIP150(num *big.Int) bool {
	return isForked(c.EIP150Block, num)
}

// IsEIP155 returns whether num is either equal to the EIP155 fork block or greater.
func (c *ChainConfig) IsEIP155(num *big.Int) bool {
	return isForked(c.EIP155Block, num)
}

// IsEIP158 returns whether num is either equal to the EIP158 fork block or greater.
func (c *ChainConfig) IsEIP158(num *big.Int) bool {
	return isForked(c.EIP158Block, num)
}

// IsByzantium returns whether num is either equal to the Byzantium fork block or greater.
func (c *ChainConfig) IsByzantium(num *big.Int) bool {
	return isForked(c.ByzantiumBlock, num)
}

// IsConstantinople returns whether num is either equal to the Constantinople fork block or greater.
func (c *ChainConfig) IsConstantinople(num *big.Int) bool {
	return isForked(c.ConstantinopleBlock, num)
}

// IsMuirGlacier returns whether num is either equal to the Muir Glacier (EIP-2384) fork block or greater.
func (c *ChainConfig) IsMuirGlacier(num *big.Int) bool {
	return isForked(c.MuirGlacierBlock, num)
}

// IsPetersburg returns whether num is either
// - equal to or greater than the PetersburgBlock fork block,
// - OR is nil, and Constantinople is active
func (c *ChainConfig) IsPetersburg(num *big.Int) bool {
	return isForked(c.PetersburgBlock, num) || c.PetersburgBlock == nil && isForked(c.ConstantinopleBlock, num)
}

// IsIstanbul returns whether num is either equal to the Istanbul fork block or greater.
func (c *ChainConfig) IsIstanbul(num *big.Int) bool {
	return isForked(c.IstanbulBlock, num)
}

// IsBerlin returns whether num is either equal to the Berlin fork block or greater.
func (c *ChainConfig) IsBerlin(num *big.Int) bool {
	return isForked(c.BerlinBlock, num)
}

// IsLondon returns whether num is either equal to the London fork block or greater.
func (c *ChainConfig) IsLondon(num *big.Int) bool {
	return isForked(c.LondonBlock, num)
}

// IsArrowGlacier returns whether num is either equal to the Arrow Glacier (EIP-4345) fork block or greater.
func (c *ChainConfig) IsArrowGlacier(num *big.Int) bool {
	return isForked(c.ArrowGlacierBlock, num)
}

// IsGrayGlacier returns whether num is either equal to the Gray Glacier (EIP-5133) fork block or greater.
func (c *ChainConfig) IsGrayGlacier(num *big.Int) bool {
	return isForked(c.GrayGlacierBlock, num)
}

// IsTerminalPoWBlock returns whether the given block is the last block of PoW stage.
func (c *ChainConfig) IsTerminalPoWBlock(parentTotalDiff *big.Int, totalDiff *big.Int) bool {
	if c.TerminalTotalDifficulty == nil {
		return false
	}
	return parentTotalDiff.Cmp(c.TerminalTotalDifficulty) < 0 && totalDiff.Cmp(c.TerminalTotalDifficulty) >= 0
}

// IsShanghai returns whether time is either equal to the Shanghai fork time or greater.
func (c *ChainConfig) IsShanghai(num *big.Int, time uint64) bool {
	return c.IsLondon(num) && isTimestampForked(c.ShanghaiTime, time)
}

// IsCancun returns whether time is either equal to the Cancun fork time or greater.
func (c *ChainConfig) IsCancun(num *big.Int, time uint64) bool {
	return c.IsLondon(num) && isTimestampForked(c.CancunTime, time)
}

// IsPrague returns whether time is either equal to the Prague fork time or greater.
func (c *ChainConfig) IsPrague(num *big.Int, time uint64) bool {
	return c.IsLondon(num) && isTimestampForked(c.PragueTime, time)
}

// IsEWASM returns whether num represents a block number after the EWASM fork
func (c *ChainConfig) IsEWASM(num *big.Int) bool {
	return isForked(c.EWASMBlock, num)
}

// Quorum
//
// IsQIP714 returns whether num represents a block number where permissions is enabled
func (c *ChainConfig) IsQIP714(num *big.Int) bool {
	return isForked(c.QIP714Block, num)
}

// Quorum
//
// IsReceiptsLimit tells whether the receipts of the block with this number are limited (ReceiptsLimitBlock).
func (c *ChainConfig) IsReceiptsLimit(num *big.Int) bool {
	return isForked(c.ReceiptsLimitBlock, num)
}

// IsMaxCodeSizeChangeBlock returns whether num represents a block number max code size
// was changed from default 24K to new value
func (c *ChainConfig) IsMaxCodeSizeChangeBlock(num *big.Int) bool {
	return isForked(c.MaxCodeSizeChangeBlock, num)
}

// Quorum
//
// GetMaxCodeSize returns maxCodeSize for the given block number
func (c *ChainConfig) GetMaxCodeSize(num *big.Int) int {
	maxCodeSize := MaxCodeSize

	if len(c.MaxCodeSizeConfig) > 0 {
		for _, data := range c.MaxCodeSizeConfig {
			if data.Block.Cmp(num) > 0 {
				break
			}
			maxCodeSize = int(data.Size) * 1024
		}
	} else if c.MaxCodeSize > 0 {
		if c.MaxCodeSizeChangeBlock != nil && c.MaxCodeSizeChangeBlock.Cmp(big.NewInt(0)) >= 0 {
			if c.IsMaxCodeSizeChangeBlock(num) {
				maxCodeSize = int(c.MaxCodeSize) * 1024
			}
		} else {
			maxCodeSize = int(c.MaxCodeSize) * 1024
		}
	}
	return maxCodeSize
}

// validates the maxCodeSizeConfig data passed in config
func (c *ChainConfig) CheckMaxCodeConfigData() error {
	if c.MaxCodeSize != 0 || (c.MaxCodeSizeChangeBlock != nil && c.MaxCodeSizeChangeBlock.Cmp(big.NewInt(0)) >= 0) {
		return errors.New("maxCodeSize & maxCodeSizeChangeBlock deprecated. Consider using maxCodeSizeConfig")
	}
	// validate max code size data
	// 1. Code size should not be less than 24 and greater than 128
	// 2. block entries are in ascending order
	prevBlock := big.NewInt(0)
	for _, data := range c.MaxCodeSizeConfig {
		if data.Size < 24 || data.Size > 128 {
			return errors.New("Genesis max code size must be between 24 and 128")
		}
		if data.Block == nil {
			return errors.New("Block number not given in maxCodeSizeConfig data")
		}
		if data.Block.Cmp(prevBlock) < 0 {
			return errors.New("invalid maxCodeSize detail, block order has to be ascending")
		}
		prevBlock = data.Block
	}

	return nil
}

// checks if changes to maxCodeSizeConfig proposed are compatible
// with already existing genesis data
func isMaxCodeSizeConfigCompatible(c1, c2 *ChainConfig, head *big.Int) (error, *big.Int, *big.Int) {
	if len(c1.MaxCodeSizeConfig) == 0 && len(c2.MaxCodeSizeConfig) == 0 {
		// maxCodeSizeConfig not used. return
		return nil, big.NewInt(0), big.NewInt(0)
	}

	// existing config had maxCodeSizeConfig and new one does not have the same return error
	if len(c1.MaxCodeSizeConfig) > 0 && len(c2.MaxCodeSizeConfig) == 0 {
		return fmt.Errorf("genesis file missing max code size information"), head, head
	}

	if len(c2.MaxCodeSizeConfig) > 0 && len(c1.MaxCodeSizeConfig) == 0 {
		return nil, big.NewInt(0), big.NewInt(0)
	}

	// check the number of records below current head in both configs
	// if they do not match throw an error
	c1RecsBelowHead := 0
	for _, data := range c1.MaxCodeSizeConfig {
		if data.Block.Cmp(head) <= 0 {
			c1RecsBelowHead++
		} else {
			break
		}
	}

	c2RecsBelowHead := 0
	for _, data := range c2.MaxCodeSizeConfig {
		if data.Block.Cmp(head) <= 0 {
			c2RecsBelowHead++
		} else {
			break
		}
	}

	// if the count of past records is not matching return error
	if c1RecsBelowHead != c2RecsBelowHead {
		return errors.New("maxCodeSizeConfig data incompatible. updating maxCodeSize for past"), head, head
	}

	// validate that each past record is matching exactly. if not return error
	for i := 0; i < c1RecsBelowHead; i++ {
		if c1.MaxCodeSizeConfig[i].Block.Cmp(c2.MaxCodeSizeConfig[i].Block) != 0 ||
			c1.MaxCodeSizeConfig[i].Size != c2.MaxCodeSizeConfig[i].Size {
			return errors.New("maxCodeSizeConfig data incompatible. maxCodeSize historical data does not match"), head, head
		}
	}

	return nil, big.NewInt(0), big.NewInt(0)
}

// /Quorum

// CheckCompatible checks whether scheduled fork transitions have been imported
// with a mismatching chain configuration.
func (c *ChainConfig) CheckCompatible(newcfg *ChainConfig, height uint64, time uint64, isQuorumEIP155Activated bool) *ConfigCompatError {
	var (
		bhead = new(big.Int).SetUint64(height)
		btime = time
	)

	// check if the maxCodesize data passed is compatible 1st
	// this is being handled separately as it can have breaks
	// at multiple block heights and cannot be handled with in
	// checkCompatible

	// compare the maxCodeSize data between the old and new config
	err, cBlock, newCfgBlock := isMaxCodeSizeConfigCompatible(c, newcfg, bhead)
	if err != nil {
		return newBlockCompatError(err.Error(), cBlock, newCfgBlock)
	}

	// Iterate checkCompatible to find the lowest conflict.
	var lasterr *ConfigCompatError
	for {
		err := c.checkCompatible(newcfg, bhead, btime, isQuorumEIP155Activated)
		if err == nil || (lasterr != nil && err.RewindToBlock == lasterr.RewindToBlock && err.RewindToTime == lasterr.RewindToTime) {
			break
		}
		lasterr = err

		if err.RewindToTime > 0 {
			btime = err.RewindToTime
		} else {
			bhead.SetUint64(err.RewindToBlock)
		}
	}
	return lasterr
}

func (bc *BlobConfig) validate() error {
	if bc.Max < 0 {
		return errors.New("max < 0")
	}
	if bc.Target < 0 {
		return errors.New("target < 0")
	}
	if bc.UpdateFraction == 0 {
		return errors.New("update fraction must be defined and non-zero")
	}
	return nil
}

// CheckConfigForkOrder checks that we don't "skip" any forks, geth isn't pluggable enough
// to guarantee that forks can be implemented in a different order than on official networks
func (c *ChainConfig) CheckConfigForkOrder() error {
	type fork struct {
		name      string
		block     *big.Int // forks up to - and including the merge - were defined with block numbers
		timestamp *uint64  // forks after the merge are scheduled using timestamps
		optional  bool     // if true, the fork may be nil and next fork is still allowed
	}
	var lastFork fork
	for _, cur := range []fork{
		{name: "homesteadBlock", block: c.HomesteadBlock},
		{name: "daoForkBlock", block: c.DAOForkBlock, optional: true},
		{name: "eip150Block", block: c.EIP150Block},
		{name: "eip155Block", block: c.EIP155Block},
		{name: "eip158Block", block: c.EIP158Block},
		{name: "byzantiumBlock", block: c.ByzantiumBlock},
		{name: "constantinopleBlock", block: c.ConstantinopleBlock},
		{name: "petersburgBlock", block: c.PetersburgBlock},
		{name: "istanbulBlock", block: c.IstanbulBlock},
		{name: "muirGlacierBlock", block: c.MuirGlacierBlock, optional: true},
		{name: "berlinBlock", block: c.BerlinBlock},
		{name: "londonBlock", block: c.LondonBlock},
		{name: "arrowGlacierBlock", block: c.ArrowGlacierBlock, optional: true},
		{name: "grayGlacierBlock", block: c.GrayGlacierBlock, optional: true},
		{name: "mergeNetsplitBlock", block: c.MergeNetsplitBlock, optional: true},
		{name: "shanghaiTime", timestamp: c.ShanghaiTime},
		{name: "cancunTime", timestamp: c.CancunTime, optional: true},
		{name: "pragueTime", timestamp: c.PragueTime, optional: true},
	} {
		if lastFork.name != "" {
			switch {
			// Non-optional forks must all be present in the chain config up to the last defined fork
			case lastFork.block == nil && lastFork.timestamp == nil && (cur.block != nil || cur.timestamp != nil):
				if cur.block != nil {
					return fmt.Errorf("unsupported fork ordering: %v not enabled, but %v enabled at block %v",
						lastFork.name, cur.name, cur.block)
				} else {
					return fmt.Errorf("unsupported fork ordering: %v not enabled, but %v enabled at timestamp %v",
						lastFork.name, cur.name, *cur.timestamp)
				}

			// Fork (whether defined by block or timestamp) must follow the fork definition sequence
			case (lastFork.block != nil && cur.block != nil) || (lastFork.timestamp != nil && cur.timestamp != nil):
				if lastFork.block != nil && lastFork.block.Cmp(cur.block) > 0 {
					return fmt.Errorf("unsupported fork ordering: %v enabled at block %v, but %v enabled at block %v",
						lastFork.name, lastFork.block, cur.name, cur.block)
				} else if lastFork.timestamp != nil && *lastFork.timestamp > *cur.timestamp {
					return fmt.Errorf("unsupported fork ordering: %v enabled at timestamp %v, but %v enabled at timestamp %v",
						lastFork.name, *lastFork.timestamp, cur.name, *cur.timestamp)
				}

				// Timestamp based forks can follow block based ones, but not the other way around
				if lastFork.timestamp != nil && cur.block != nil {
					return fmt.Errorf("unsupported fork ordering: %v used timestamp ordering, but %v reverted to block ordering",
						lastFork.name, cur.name)
				}
			}
		}
		// If it was optional and not set, then ignore it
		if !cur.optional || (cur.block != nil || cur.timestamp != nil) {
			lastFork = cur
		}
	}

	// The Prague fork builds on the Cancun fork (the blobs and the beacon root of the header): it can not be
	// scheduled without it.
	if c.PragueTime != nil && c.CancunTime == nil {
		return errors.New("unsupported fork ordering: cancunTime not enabled, but pragueTime enabled")
	}

	// The blob schedule entries which are given must be valid. An entry which is missing is
	// not an error here (upstream asks for one): the fork takes its default.
	if bsc := c.BlobScheduleConfig; bsc != nil {
		for _, cur := range []struct {
			name   string
			config *BlobConfig
		}{
			{name: "cancun", config: bsc.Cancun},
			{name: "prague", config: bsc.Prague},
		} {
			if cur.config != nil {
				if err := cur.config.validate(); err != nil {
					return fmt.Errorf("invalid blob configuration for fork %s: %v", cur.name, err)
				}
			}
		}
	}
	return nil
}

// checkBLSKeys is the check of the keys of the certificates of a chained engine which needs no chain id: one entry with a key
// and a proof for each validator and for no other, and no key for two. The proofs are checked where the chain id is known.
func checkBLSKeys(engine string, validators []common.Address, keys map[common.Address]BLSKey) error {
	if len(keys) == 0 {
		return nil
	}
	if len(keys) != len(validators) {
		return fmt.Errorf("%s: bls-keys has %d entries for %d validators", engine, len(keys), len(validators))
	}
	used := make(map[string]common.Address, len(keys))
	for _, v := range validators {
		k, ok := keys[v]
		if !ok {
			return fmt.Errorf("%s: bls-keys has no entry for the validator %s", engine, v.Hex())
		}
		if len(k.Key) != 48 || len(k.Proof) != 96 {
			return fmt.Errorf("%s: bls-keys, the entry of %s has a key of %d bytes and a proof of %d (48 and 96 are needed)", engine, v.Hex(), len(k.Key), len(k.Proof))
		}
		if other, dup := used[string(k.Key)]; dup {
			return fmt.Errorf("%s: bls-keys, %s and %s have one key", engine, v.Hex(), other.Hex())
		}
		used[string(k.Key)] = v
	}
	return nil
}

// CheckChainedBLSChange refuses a change of the BLS keys of Jolteon, chained HotStuff, Fast-HotStuff or MonadBFT once the chain has blocks:
// they are of the genesis, and a header made for one set does not verify with another (a chain cannot switch the form of its
// certificates). It is a plain error and not a ConfigCompatError: the node does not start, as a rewind of the chain would not mend
// it (a compat error with a rewind to block 0 is not even returned by the setup of the genesis, which writes the new config).
func (c *ChainConfig) CheckChainedBLSChange(newcfg *ChainConfig) error {
	same := func(a, b map[common.Address]BLSKey) bool {
		return maps.EqualFunc(a, b, func(x, y BLSKey) bool { return bytes.Equal(x.Key, y.Key) && bytes.Equal(x.Proof, y.Proof) })
	}
	keysOf := func(cfg *ChainConfig) (j, h, f, m map[common.Address]BLSKey) {
		if cfg.Jolteon != nil {
			j = cfg.Jolteon.BLSKeys
		}
		if cfg.ChainedHotStuff != nil {
			h = cfg.ChainedHotStuff.BLSKeys
		}
		if cfg.FastHotStuff != nil {
			f = cfg.FastHotStuff.BLSKeys
		}
		if cfg.MonadBFT != nil {
			m = cfg.MonadBFT.BLSKeys
		}
		return
	}
	oj, oh, of, om := keysOf(c)
	nj, nh, nf, nm := keysOf(newcfg)
	for _, e := range []struct {
		name     string
		old, new map[common.Address]BLSKey
	}{{"jolteon", oj, nj}, {"chainedhotstuff", oh, nh}, {"fasthotstuff", of, nf}, {"monadbft", om, nm}} {
		if !same(e.old, e.new) {
			return fmt.Errorf("the bls-keys of %s cannot change on a chain which has blocks (the certificates of its blocks are of the keys of its genesis)", e.name)
		}
	}
	return nil
}

// MinChainedEpoch is the shortest epoch of the validator votes of a chained engine: a checkpoint has to be committed before the
// next one may change the list, which takes a few blocks.
const MinChainedEpoch = 8

func checkChainedVoting(engine string, validators int, block *big.Int, epoch uint64) error {
	if block == nil {
		if epoch != 0 {
			return fmt.Errorf("%s: epoch is set and validator-vote-block is not", engine)
		}
		return nil
	}
	if block.Sign() <= 0 || !block.IsUint64() {
		return fmt.Errorf("%s: validator-vote-block must be a block above 0", engine)
	}
	if validators < 4 {
		return fmt.Errorf("%s: validator votes need at least four validators in the genesis, it has %d", engine, validators)
	}
	if epoch != 0 && epoch < MinChainedEpoch {
		return fmt.Errorf("%s: the epoch of the validator votes is at least %d blocks", engine, MinChainedEpoch)
	}
	// the number of the first checkpoint is computed in 64 bits: a block or an epoch which is not of this world would wrap it
	const far = 1 << 62
	if block.Cmp(new(big.Int).SetUint64(far)) >= 0 || epoch >= far {
		return fmt.Errorf("%s: validator-vote-block and epoch must be below 2^62", engine)
	}
	return nil
}

// ChainedVoting is the validator voting of a Jolteon, chained HotStuff, Fast-HotStuff or MonadBFT chain: the first block which may carry a vote (nil:
// never) and the epoch (0: the default). It is not ValidatorVoting: the rules of a sealed chain (core/sealed_chain.go) are for
// engines whose head is final, and the head of a chained engine can move to a sibling block.
func (c *ChainConfig) ChainedVoting() (block *big.Int, epoch uint64, ok bool) {
	switch {
	case c.Jolteon != nil:
		return c.Jolteon.ValidatorVoteBlock, c.Jolteon.Epoch, true
	case c.ChainedHotStuff != nil:
		return c.ChainedHotStuff.ValidatorVoteBlock, c.ChainedHotStuff.Epoch, true
	case c.FastHotStuff != nil:
		return c.FastHotStuff.ValidatorVoteBlock, c.FastHotStuff.Epoch, true
	case c.MonadBFT != nil:
		return c.MonadBFT.ValidatorVoteBlock, c.MonadBFT.Epoch, true
	}
	return nil, 0, false
}

// CheckChainedVotingChange refuses a change of the validator voting of Jolteon, chained HotStuff, Fast-HotStuff or MonadBFT once the chain has blocks: the
// lists of the checkpoints come from it. Like the BLS keys it is a plain error: the node does not start.
func (c *ChainConfig) CheckChainedVotingChange(newcfg *ChainConfig) error {
	ob, oe, _ := c.ChainedVoting()
	nb, ne, _ := newcfg.ChainedVoting()
	if (ob == nil) != (nb == nil) || ob != nil && ob.Cmp(nb) != 0 || epochOrDefault(oe) != epochOrDefault(ne) {
		return fmt.Errorf("the validator-vote-block and the epoch of the validator votes cannot change on a chain which has blocks")
	}
	return nil
}

func (c *ChainConfig) checkCompatible(newcfg *ChainConfig, head *big.Int, headTimestamp uint64, isSmiloEIP155Activated bool) *ConfigCompatError {
	// The setting of the state: it can not change once the chain has blocks (the state roots would not match).
	if c.NoSmiloPay != newcfg.NoSmiloPay && head != nil && head.Sign() > 0 {
		return newBlockCompatError("noSmiloPay", big.NewInt(0), big.NewInt(0))
	}
	if c.PoW != nil && newcfg.PoW != nil && isForkIncompatible(c.PoW.ECIP1099Block, newcfg.PoW.ECIP1099Block, head) {
		return newBlockCompatError("Etchash (ECIP-1099) fork block", c.PoW.ECIP1099Block, newcfg.PoW.ECIP1099Block)
	}
	if err := c.checkClassicCompatible(newcfg, head); err != nil {
		return err
	}
	if err := c.checkValidatorVoteCompatible(newcfg, head); err != nil {
		return err
	}
	if err := c.checkBLSCompatible(newcfg, head); err != nil {
		return err
	}
	if isForkIncompatible(c.ReceiptsLimitBlock, newcfg.ReceiptsLimitBlock, head) {
		return newBlockCompatError("receipts limit fork block", c.ReceiptsLimitBlock, newcfg.ReceiptsLimitBlock)
	}
	if isForkIncompatible(c.HomesteadBlock, newcfg.HomesteadBlock, head) {
		return newBlockCompatError("Homestead fork block", c.HomesteadBlock, newcfg.HomesteadBlock)
	}
	if isForkIncompatible(c.DAOForkBlock, newcfg.DAOForkBlock, head) {
		return newBlockCompatError("DAO fork block", c.DAOForkBlock, newcfg.DAOForkBlock)
	}
	if c.IsDAOFork(head) && c.DAOForkSupport != newcfg.DAOForkSupport {
		return newBlockCompatError("DAO fork support flag", c.DAOForkBlock, newcfg.DAOForkBlock)
	}
	if isForkIncompatible(c.EIP150Block, newcfg.EIP150Block, head) {
		return newBlockCompatError("EIP150 fork block", c.EIP150Block, newcfg.EIP150Block)
	}
	if isSmiloEIP155Activated && c.ChainID != nil && isForkIncompatible(c.EIP155Block, newcfg.EIP155Block, head) {
		return newBlockCompatError("EIP155 fork block", c.EIP155Block, newcfg.EIP155Block)
	}
	if isSmiloEIP155Activated && c.ChainID != nil && c.IsEIP155(head) && !configNumEqual(c.ChainID, newcfg.ChainID) {
		return newBlockCompatError("EIP155 chain ID", c.ChainID, newcfg.ChainID)
	}
	if isForkIncompatible(c.EIP158Block, newcfg.EIP158Block, head) {
		return newBlockCompatError("EIP158 fork block", c.EIP158Block, newcfg.EIP158Block)
	}
	if c.IsEIP158(head) && !configNumEqual(c.ChainID, newcfg.ChainID) {
		return newBlockCompatError("EIP158 chain ID", c.EIP158Block, newcfg.EIP158Block)
	}
	if isForkIncompatible(c.ByzantiumBlock, newcfg.ByzantiumBlock, head) {
		return newBlockCompatError("Byzantium fork block", c.ByzantiumBlock, newcfg.ByzantiumBlock)
	}
	if isForkIncompatible(c.ConstantinopleBlock, newcfg.ConstantinopleBlock, head) {
		return newBlockCompatError("Constantinople fork block", c.ConstantinopleBlock, newcfg.ConstantinopleBlock)
	}
	if isForkIncompatible(c.PetersburgBlock, newcfg.PetersburgBlock, head) {
		// the only case where we allow Petersburg to be set in the past is if it is equal to Constantinople
		// mainly to satisfy fork ordering requirements which state that Petersburg fork be set if Constantinople fork is set
		if isForkIncompatible(c.ConstantinopleBlock, newcfg.PetersburgBlock, head) {
			return newBlockCompatError("Petersburg fork block", c.PetersburgBlock, newcfg.PetersburgBlock)
		}
	}
	if isForkIncompatible(c.IstanbulBlock, newcfg.IstanbulBlock, head) {
		return newBlockCompatError("Istanbul fork block", c.IstanbulBlock, newcfg.IstanbulBlock)
	}
	if isForkIncompatible(c.MuirGlacierBlock, newcfg.MuirGlacierBlock, head) {
		return newBlockCompatError("Muir Glacier fork block", c.MuirGlacierBlock, newcfg.MuirGlacierBlock)
	}
	if isForkIncompatible(c.BerlinBlock, newcfg.BerlinBlock, head) {
		return newBlockCompatError("Berlin fork block", c.BerlinBlock, newcfg.BerlinBlock)
	}
	if isForkIncompatible(c.LondonBlock, newcfg.LondonBlock, head) {
		return newBlockCompatError("London fork block", c.LondonBlock, newcfg.LondonBlock)
	}
	if isForkIncompatible(c.ArrowGlacierBlock, newcfg.ArrowGlacierBlock, head) {
		return newBlockCompatError("Arrow Glacier fork block", c.ArrowGlacierBlock, newcfg.ArrowGlacierBlock)
	}
	if isForkIncompatible(c.GrayGlacierBlock, newcfg.GrayGlacierBlock, head) {
		return newBlockCompatError("Gray Glacier fork block", c.GrayGlacierBlock, newcfg.GrayGlacierBlock)
	}
	if isForkIncompatible(c.MergeNetsplitBlock, newcfg.MergeNetsplitBlock, head) {
		return newBlockCompatError("Merge netsplit fork block", c.MergeNetsplitBlock, newcfg.MergeNetsplitBlock)
	}
	if isForkTimestampIncompatible(c.ShanghaiTime, newcfg.ShanghaiTime, headTimestamp) {
		return newTimestampCompatError("Shanghai fork timestamp", c.ShanghaiTime, newcfg.ShanghaiTime)
	}
	if isForkTimestampIncompatible(c.CancunTime, newcfg.CancunTime, headTimestamp) {
		return newTimestampCompatError("Cancun fork timestamp", c.CancunTime, newcfg.CancunTime)
	}
	if isForkTimestampIncompatible(c.PragueTime, newcfg.PragueTime, headTimestamp) {
		return newTimestampCompatError("Prague fork timestamp", c.PragueTime, newcfg.PragueTime)
	}
	if isForkIncompatible(c.EWASMBlock, newcfg.EWASMBlock, head) {
		return newBlockCompatError("ewasm fork block", c.EWASMBlock, newcfg.EWASMBlock)
	}
	if c.Istanbul != nil && newcfg.Istanbul != nil && isForkIncompatible(c.Istanbul.Ceil2Nby3Block, newcfg.Istanbul.Ceil2Nby3Block, head) {
		return newBlockCompatError("Ceil 2N/3 fork block", c.Istanbul.Ceil2Nby3Block, newcfg.Istanbul.Ceil2Nby3Block)
	}
	if isForkIncompatible(c.QIP714Block, newcfg.QIP714Block, head) {
		return newBlockCompatError("permissions fork block", c.QIP714Block, newcfg.QIP714Block)
	}
	if newcfg.MaxCodeSizeChangeBlock != nil && isForkIncompatible(c.MaxCodeSizeChangeBlock, newcfg.MaxCodeSizeChangeBlock, head) {
		return newBlockCompatError("max code size change fork block", c.MaxCodeSizeChangeBlock, newcfg.MaxCodeSizeChangeBlock)
	}
	return c.checkZBFTCompatible(newcfg, head)
}

//func (c *ChainConfig) GetEnodeWhitelist() []string {
//	c.mu.RLock()
//	defer c.mu.RUnlock()
//
//	return c.EnodeWhitelist
//}
//func (c *ChainConfig) SetEnodeWhitelist(l []string) {
//	c.mu.Lock()
//	defer c.mu.Unlock()
//
//	c.EnodeWhitelist = l
//}
//func (c *ChainConfig) SortEnodeWhitelist() {
//	c.mu.Lock()
//	defer c.mu.Unlock()
//
//	sort.Strings(c.EnodeWhitelist)
//}
//
//func (c *ChainConfig) GetGlienickeDeployer() common.Address {
//	c.mu.RLock()
//	defer c.mu.RUnlock()
//
//	return c.GlienickeDeployer
//}
//func (c *ChainConfig) SetGlienickeDeployer(a common.Address) {
//	c.mu.Lock()
//	defer c.mu.Unlock()
//
//	c.GlienickeDeployer = a
//}
//
//func (c *ChainConfig) GetGlienickeBytecode() string {
//	c.mu.RLock()
//	defer c.mu.RUnlock()
//
//	return c.GlienickeBytecode
//}
//func (c *ChainConfig) SetGlienickeBytecode(s string) {
//	c.mu.Lock()
//	defer c.mu.Unlock()
//
//	c.GlienickeBytecode = s
//}
//
//func (c *ChainConfig) GetGlienickeABI() string {
//	c.mu.RLock()
//	defer c.mu.RUnlock()
//
//	return c.GlienickeABI
//}
//func (c *ChainConfig) SetGlienickeABI(s string) {
//	c.GlienickeABI = s
//}

func (c *ChainConfig) Copy() *ChainConfig {
	cfg := &ChainConfig{
		DAOForkSupport: c.DAOForkSupport,
	}
	if c.Ethash != nil {
		cfg.Ethash = &(*c.Ethash)
	}
	if c.Clique != nil {
		cfg.Clique = &(*c.Clique)
	}
	if c.Istanbul != nil {
		cfg.Istanbul = &(*c.Istanbul)
	}
	if c.Tendermint != nil {
		cfg.Tendermint = &(*c.Tendermint)
	}
	if c.OracleContractConfig != nil {
		cfg.OracleContractConfig = c.OracleContractConfig
	}
	if c.ChainID != nil {
		cfg.ChainID = big.NewInt(0).Set(c.ChainID)
	}
	if c.HomesteadBlock != nil {
		cfg.HomesteadBlock = big.NewInt(0).Set(c.HomesteadBlock)
	}
	if c.DAOForkBlock != nil {
		cfg.DAOForkBlock = big.NewInt(0).Set(c.DAOForkBlock)
	}
	if c.EIP150Block != nil {
		cfg.EIP150Block = big.NewInt(0).Set(c.EIP150Block)
	}
	if c.EIP155Block != nil {
		cfg.EIP155Block = big.NewInt(0).Set(c.EIP155Block)
	}
	if c.EIP158Block != nil {
		cfg.EIP158Block = big.NewInt(0).Set(c.EIP158Block)
	}
	if c.ByzantiumBlock != nil {
		cfg.ByzantiumBlock = big.NewInt(0).Set(c.ByzantiumBlock)
	}
	if c.ConstantinopleBlock != nil {
		cfg.ConstantinopleBlock = big.NewInt(0).Set(c.ConstantinopleBlock)
	}
	if c.PetersburgBlock != nil {
		cfg.PetersburgBlock = big.NewInt(0).Set(c.PetersburgBlock)
	}
	if c.EWASMBlock != nil {
		cfg.EWASMBlock = big.NewInt(0).Set(c.EWASMBlock)
	}

	return cfg
}

// isForkIncompatible returns true if a fork scheduled at s1 cannot be rescheduled to
// block s2 because head is already past the fork.
func isForkIncompatible(s1, s2, head *big.Int) bool {
	return (isForked(s1, head) || isForked(s2, head)) && !configNumEqual(s1, s2)
}

// LatestFork returns the latest time-based fork that would be active for the given time.
func (c *ChainConfig) LatestFork(time uint64) forks.Fork {
	// Assume last non-time-based fork has passed.
	london := c.LondonBlock

	switch {
	case c.IsPrague(london, time):
		return forks.Prague
	case c.IsCancun(london, time):
		return forks.Cancun
	case c.IsShanghai(london, time):
		return forks.Shanghai
	default:
		return forks.Paris
	}
}

// MinGasLimit is the lowest gas limit a block of the chain may have: go-smilo's (a high floor, params.MinGasLimit) or,
// on a chain without SmiloPay, which is an Ethereum chain, the one of go-ethereum (5000).
func (c *ChainConfig) MinGasLimit() uint64 {
	if c.SmiloPayOff() {
		return EthereumMinGasLimit
	}
	return MinGasLimit
}

// SmiloPayOff reports whether the chain is an Ethereum chain as far as fees and state go (NoSmiloPay).
func (c *ChainConfig) SmiloPayOff() bool {
	return c != nil && c.NoSmiloPay
}

// BlobConfig returns the blob config associated with the provided fork.
func (c *ChainConfig) BlobConfig(fork forks.Fork) *BlobConfig {
	switch fork {
	case forks.Prague:
		return DefaultPragueBlobConfig
	case forks.Cancun:
		return DefaultCancunBlobConfig
	default:
		return nil
	}
}

// ActiveSystemContracts returns the currently active system contracts at the
// given timestamp.
func (c *ChainConfig) ActiveSystemContracts(time uint64) map[string]common.Address {
	fork := c.LatestFork(time)
	active := make(map[string]common.Address)
	if fork >= forks.Prague {
		active["CONSOLIDATION_REQUEST_PREDEPLOY_ADDRESS"] = ConsolidationQueueAddress
		active["DEPOSIT_CONTRACT_ADDRESS"] = c.DepositContractAddress
		active["HISTORY_STORAGE_ADDRESS"] = HistoryStorageAddress
		active["WITHDRAWAL_REQUEST_PREDEPLOY_ADDRESS"] = WithdrawalQueueAddress
	}
	if fork >= forks.Cancun {
		active["BEACON_ROOTS_ADDRESS"] = BeaconRootsAddress
	}
	return active
}

// Timestamp returns the timestamp associated with the fork or returns nil if
// the fork isn't defined or isn't a time-based fork.
func (c *ChainConfig) Timestamp(fork forks.Fork) *uint64 {
	switch {
	case fork == forks.Prague:
		return c.PragueTime
	case fork == forks.Cancun:
		return c.CancunTime
	case fork == forks.Shanghai:
		return c.ShanghaiTime
	default:
		return nil
	}
}

func newUint64(val uint64) *uint64 { return &val }

// isForkTimestampIncompatible returns true if a fork scheduled at timestamp s1 cannot be rescheduled to
// timestamp s2 because head is already past the fork.
func isForkTimestampIncompatible(s1, s2 *uint64, head uint64) bool {
	return (isTimestampForked(s1, head) || isTimestampForked(s2, head)) && !configTimestampEqual(s1, s2)
}

// isForked returns whether a fork scheduled at block s is active at the given head block.
func isForked(s, head *big.Int) bool {
	if s == nil || head == nil {
		return false
	}
	return s.Cmp(head) <= 0
}

// isTimestampForked returns whether a fork scheduled at timestamp s is active at the given head timestamp.
func isTimestampForked(s *uint64, head uint64) bool {
	if s == nil {
		return false
	}
	return *s <= head
}

func configNumEqual(x, y *big.Int) bool {
	if x == nil {
		return y == nil
	}
	if y == nil {
		return x == nil
	}
	return x.Cmp(y) == 0
}

func configTimestampEqual(x, y *uint64) bool {
	if x == nil {
		return y == nil
	}
	if y == nil {
		return x == nil
	}
	return *x == *y
}

// ConfigCompatError is raised if the locally-stored blockchain is initialised with a
// ChainConfig that would alter the past.
type ConfigCompatError struct {
	What string

	// block numbers of the stored and new configurations if block based forking
	StoredBlock, NewBlock *big.Int

	// timestamps of the stored and new configurations if time based forking
	StoredTime, NewTime *uint64

	// the block number to which the local chain must be rewound to correct the error
	RewindToBlock uint64

	// the timestamp to which the local chain must be rewound to correct the error
	RewindToTime uint64
}

func newBlockCompatError(what string, storedblock, newblock *big.Int) *ConfigCompatError {
	var rew *big.Int
	switch {
	case storedblock == nil:
		rew = newblock
	case newblock == nil || storedblock.Cmp(newblock) < 0:
		rew = storedblock
	default:
		rew = newblock
	}
	err := &ConfigCompatError{
		What:          what,
		StoredBlock:   storedblock,
		NewBlock:      newblock,
		RewindToBlock: 0,
	}
	if rew != nil && rew.Sign() > 0 {
		err.RewindToBlock = rew.Uint64() - 1
	}
	return err
}

func newTimestampCompatError(what string, storedtime, newtime *uint64) *ConfigCompatError {
	var rew *uint64
	switch {
	case storedtime == nil:
		rew = newtime
	case newtime == nil || *storedtime < *newtime:
		rew = storedtime
	default:
		rew = newtime
	}
	err := &ConfigCompatError{
		What:         what,
		StoredTime:   storedtime,
		NewTime:      newtime,
		RewindToTime: 0,
	}
	if rew != nil && *rew != 0 {
		err.RewindToTime = *rew - 1
	}
	return err
}

func (err *ConfigCompatError) Error() string {
	if err.StoredBlock != nil {
		return fmt.Sprintf("mismatching %s in database (have block %d, want block %d, rewindto block %d)", err.What, err.StoredBlock, err.NewBlock, err.RewindToBlock)
	}

	if err.StoredTime == nil && err.NewTime == nil {
		return ""
	} else if err.StoredTime == nil && err.NewTime != nil {
		return fmt.Sprintf("mismatching %s in database (have timestamp nil, want timestamp %d, rewindto timestamp %d)", err.What, *err.NewTime, err.RewindToTime)
	} else if err.StoredTime != nil && err.NewTime == nil {
		return fmt.Sprintf("mismatching %s in database (have timestamp %d, want timestamp nil, rewindto timestamp %d)", err.What, *err.StoredTime, err.RewindToTime)
	}
	return fmt.Sprintf("mismatching %s in database (have timestamp %d, want timestamp %d, rewindto timestamp %d)", err.What, *err.StoredTime, *err.NewTime, err.RewindToTime)
}

// Rules wraps ChainConfig and is merely syntactic sugar or can be used for functions
// that do not have or require information about the block.
//
// Rules is a one time interface meaning that it shouldn't be used in between transition
// phases.
type Rules struct {
	ChainID                                                 *big.Int
	IsHomestead, IsEIP150, IsEIP155, IsEIP158               bool
	IsByzantium, IsConstantinople, IsPetersburg, IsIstanbul bool
	IsBerlin, IsLondon                                      bool
	IsMerge, IsShanghai, IsCancun, IsPrague                 bool
	// The single EIPs which Ethereum Classic has without the bundle which has them in Ethereum (ClassicConfig). On other chains
	// they are the bundle: IsEIP160 = IsEIP158, IsEIP3529 = IsEIP3541 = IsLondon, IsEIP3651 = IsEIP3855 = IsEIP3860 = IsShanghai.
	IsEIP160, IsEIP3529, IsEIP3541, IsEIP3651, IsEIP3855, IsEIP3860 bool
	// IsClassic is a chain with the rule set of Ethereum Classic: the single-EIP flags above are the ones to read (the jump table is composed from them).
	IsClassic bool
}

// Rules ensures c's ChainID is not nil.
func (c *ChainConfig) Rules(num *big.Int, isMerge bool, timestamp uint64) Rules {
	chainID := c.ChainID
	if chainID == nil {
		chainID = new(big.Int)
	}
	// disallow setting Merge out of order
	isMerge = isMerge && c.IsLondon(num)
	return Rules{
		ChainID:          new(big.Int).Set(chainID),
		IsHomestead:      c.IsHomestead(num),
		IsEIP150:         c.IsEIP150(num),
		IsEIP155:         c.IsEIP155(num),
		IsEIP158:         c.IsEIP158(num),
		IsByzantium:      c.IsByzantium(num),
		IsConstantinople: c.IsConstantinople(num),
		IsPetersburg:     c.IsPetersburg(num),
		IsIstanbul:       c.IsIstanbul(num),
		IsBerlin:         c.IsBerlin(num),
		IsLondon:         c.IsLondon(num),
		IsMerge:          isMerge,
		IsShanghai:       c.IsShanghai(num, timestamp),
		IsCancun:         c.IsCancun(num, timestamp),
		IsPrague:         c.IsPrague(num, timestamp),
		IsEIP160:         c.IsEIP160(num),
		IsEIP3529:        c.IsEIP3529(num),
		IsEIP3541:        c.IsEIP3541(num),
		IsEIP3651:        c.IsEIP3651(num, timestamp),
		IsEIP3855:        c.IsEIP3855(num, timestamp),
		IsEIP3860:        c.IsEIP3860(num, timestamp),
		IsClassic:        c.IsClassic(),
	}
}

// IsEpochChain tells whether the chain has the engines which end an epoch with a committee in the header (the Tendermint
// family): Tendermint, and ZBFT.
func (c *ChainConfig) IsEpochChain() bool {
	return c.Tendermint != nil || c.ZBFT != nil
}
