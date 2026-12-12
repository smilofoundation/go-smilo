package params

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The network ids of Ethereum Classic and Mordor (the id of the handshake of the peers; ETC shares the id 1 with Ethereum and is told
// apart by its genesis hash and its fork id).
const (
	ClassicNetworkID = 1
	MordorNetworkID  = 7
)

var (
	// ClassicGenesisHash is the hash of the genesis block of Ethereum Classic: the one of Ethereum (the alloc and the header are
	// the same). A node of go-smilo gets it with noSmiloPay, which the config below has: MainnetGenesisHash is the hash of the
	// Smilo encoding of the same block.
	ClassicGenesisHash = common.HexToHash("0xd4e56740f876aef8c010b86a40d5f56745a118d0906a34e69aec8c0db1cb8fa3")
	// MordorGenesisHash is the hash of the genesis block of Mordor, the test network of Ethereum Classic.
	MordorGenesisHash = common.HexToHash("0xa68ebde7932eccb177d38d55dcc6461a019dd795a681e59b5a3e4f3a7259a3f1")

	// ClassicChainConfig and MordorChainConfig are the configs of the two networks (NewClassicChainConfig, NewMordorChainConfig), for
	// the tests and the readers of them: a genesis takes a new config of its own.
	ClassicChainConfig = NewClassicChainConfig()
	MordorChainConfig  = NewMordorChainConfig()

	// ClassicBootnodes are the enode URLs of the bootstrap nodes of Ethereum Classic (core-geth params/bootnodes_classic.go).
	ClassicBootnodes = []string{
		"enode://6b6ea53a498f0895c10269a3a74b777286bd467de6425c3b512740fcc7fbc8cd281dca4ab041dd97d62b38f3d0b5b05e71f48d28a3a2f4b5de40fe1f6bf05531@157.245.77.211:30303", // AMS
		"enode://16264d48df59c3492972d96bf8a39dd38bab165809a3a4bb161859a337de38b2959cc98efea94355c7a7177cd020867c683aed934dbd6bc937d9e6b61d94d8d9@64.225.0.245:30303",   // NYC
		"enode://55bbc7f0ffa2af2ceca997ec195a98768144a163d389ae87b808dff8a861618405c2582451bbb6022e429e4bcd6b0e895e86160db6e93cdadbcfd80faacf6f06@164.90.144.106:30303", // SFO
	}
	// MordorBootnodes is empty: the only bootnode of core-geth (24.199.107.164) does not answer (2026-12-12), Mordor is found by DNS.
	MordorBootnodes = []string{}

	// The DNS trees of the nodes of Ethereum Classic (the key of the ETC Cooperative).
	classicDNSNetwork = "enrtree://AJE62Q4DUX4QMMXEHCSSCSC65TDHZYSMONSD64P3WULVLSF6MRQ3K@all.classic.etcdisco.net"
	mordorDNSNetwork  = "enrtree://AJE62Q4DUX4QMMXEHCSSCSC65TDHZYSMONSD64P3WULVLSF6MRQ3K@all.mordor.etcdisco.net"

	// ClassicRequiredBlocks and MordorRequiredBlocks are the blocks which a peer must have (core-geth RequireBlockHashes): a node
	// which has other ones for these numbers is on another chain.
	ClassicRequiredBlocks = map[uint64]common.Hash{
		1_920_000: common.HexToHash("0x94365e3a8c0b35089c1d1195081fe7489b528a84b22199c916180db8b28ade7f"),
		2_500_000: common.HexToHash("0xca12c63534f565899681965528d536c52cb05b7c48e269c2a6cb77ad864d878a"),
	}
	MordorRequiredBlocks = map[uint64]common.Hash{
		840_013: common.HexToHash("0x2ceada2b191879b71a5bcf2241dd9bc50d6d953f1640e62f9c2cee941dc61c9d"),
		840_014: common.HexToHash("0x8ec29dd692c8985b82410817bac232fc82805b746538d17bc924624fe74a0fcf"),
	}
)

func init() {
	KnownDNSNetworks[ClassicGenesisHash] = classicDNSNetwork
	KnownDNSNetworks[MordorGenesisHash] = mordorDNSNetwork
}

// NewClassicChainConfig returns a new config of Ethereum Classic (chain 61, network 1): the forks of core-geth (params/config_classic.go)
// in the shape of this node. The names of the forks of ETC: Atlantis 8,772,000 (the empty accounts of EIP-161, EIP-170, and the
// Byzantium set but not its bomb delay), Agharta 9,573,000 (Constantinople without EIP-1283), Phoenix 10,500,839 (Istanbul), Thanos
// 11,700,000 (Etchash), Magneto 13,189,133 (Berlin), Mystique 14,525,000 (EIP-3529 and 3541), Spiral 19,250,000 (EIP-3651, 3855,
// 3860). ECBP-1100 (MESS, 11,380,000 to 19,250,000) is not implemented. A new one for each call: the config of a genesis is changed
// by the node (overrides, defaults), never a shared one.
func NewClassicChainConfig() *ChainConfig {
	return &ChainConfig{
		ChainID:                    big.NewInt(61),
		NoSmiloPay:                 true,
		CustomTransactionSizeLimit: 32,   // what `geth init` gives a genesis file which has none
		IsGas:                      true, // gas is charged and not refunded (`geth init` sets these three for a chain with noSmiloPay)
		HomesteadBlock:             big.NewInt(1_150_000),
		EIP150Block:                big.NewInt(2_500_000),
		EIP155Block:                big.NewInt(3_000_000),
		EIP158Block:                big.NewInt(8_772_000),
		ByzantiumBlock:             big.NewInt(8_772_000),
		ConstantinopleBlock:        big.NewInt(9_573_000),
		PetersburgBlock:            big.NewInt(9_573_000),
		IstanbulBlock:              big.NewInt(10_500_839),
		BerlinBlock:                big.NewInt(13_189_133),
		PoW: &PoWConfig{
			ECIP1099Block: big.NewInt(11_700_000),
			Classic: &ClassicConfig{
				EIP160Block:        big.NewInt(3_000_000),
				ECIP1010PauseBlock: big.NewInt(3_000_000),
				ECIP1010Length:     big.NewInt(2_000_000),
				ECIP1017Block:      big.NewInt(5_000_000),
				ECIP1017EraRounds:  big.NewInt(5_000_000),
				ECIP1041Block:      big.NewInt(5_900_000),
				EIP3529Block:       big.NewInt(14_525_000),
				EIP3541Block:       big.NewInt(14_525_000),
				EIP3651Block:       big.NewInt(19_250_000),
				EIP3855Block:       big.NewInt(19_250_000),
				EIP3860Block:       big.NewInt(19_250_000),
			},
		},
	}
}

// NewMordorChainConfig is the config of Mordor, the test network of Ethereum Classic (chain 63, network 7): core-geth's
// params/config_mordor.go. Everything up to Atlantis and the bomb are off from the genesis, the eras of the rewards are 2,000,000
// blocks.
func NewMordorChainConfig() *ChainConfig {
	return &ChainConfig{
		ChainID:                    big.NewInt(63),
		NoSmiloPay:                 true,
		CustomTransactionSizeLimit: 32,
		IsGas:                      true, // gas is charged and not refunded (`geth init` sets these three for a chain with noSmiloPay)
		HomesteadBlock:             big.NewInt(0),
		EIP150Block:                big.NewInt(0),
		EIP155Block:                big.NewInt(0),
		EIP158Block:                big.NewInt(0),
		ByzantiumBlock:             big.NewInt(0),
		ConstantinopleBlock:        big.NewInt(301_243),
		PetersburgBlock:            big.NewInt(301_243),
		IstanbulBlock:              big.NewInt(999_983),
		BerlinBlock:                big.NewInt(3_985_893),
		PoW: &PoWConfig{
			ECIP1099Block: big.NewInt(2_520_000),
			Classic: &ClassicConfig{
				EIP160Block:       big.NewInt(0),
				ECIP1017Block:     big.NewInt(0),
				ECIP1017EraRounds: big.NewInt(2_000_000),
				ECIP1041Block:     big.NewInt(0),
				EIP3529Block:      big.NewInt(5_520_000),
				EIP3541Block:      big.NewInt(5_520_000),
				EIP3651Block:      big.NewInt(9_957_000),
				EIP3855Block:      big.NewInt(9_957_000),
				EIP3860Block:      big.NewInt(9_957_000),
			},
		},
	}
}
