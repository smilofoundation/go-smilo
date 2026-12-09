package core

import (
	"fmt"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"net"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// goldenGenesisBlocks are the genesis blocks of the presets and of a few chains of every fork: a chain which has no
// Cancun fork (no CancunTime) must keep the header, and so the hash, of its genesis.
func goldenGenesisBlocks(t *testing.T) map[string]*types.Block {
	blocks := map[string]*types.Block{}
	for name, genesis := range map[string]*Genesis{
		"mainnet":   DefaultGenesisBlock(),
		"testnet":   DefaultTestnetGenesisBlock(),
		"rinkeby":   DefaultRinkebyGenesisBlock(),
		"goerli":    DefaultGoerliGenesisBlock(),
		"sport":     DefaultSportGenesisBlock(),
		"developer": DeveloperGenesisBlock(15, 11_500_000, common.HexToAddress("0x71562b71999873DB5b286dF957af199Ec94617F7")),
	} {
		blocks[name] = genesis.ToBlock(nil)
	}

	zero := big.NewInt(0)
	london := &Genesis{
		Config: &params.ChainConfig{
			ChainID: big.NewInt(1337), HomesteadBlock: zero, EIP150Block: zero, EIP155Block: zero, EIP158Block: zero,
			ByzantiumBlock: zero, ConstantinopleBlock: zero, PetersburgBlock: zero, IstanbulBlock: zero,
			BerlinBlock: zero, LondonBlock: zero, Ethash: new(params.EthashConfig),
		},
		Difficulty: big.NewInt(1),
		GasLimit:   params.GenesisGasLimit,
		Alloc:      GenesisAlloc{common.HexToAddress("0x01"): {Balance: big.NewInt(100)}},
	}
	blocks["london"] = london.ToBlock(nil)

	shanghaiConfig := *london.Config
	shanghaiConfig.ShanghaiTime = new(uint64)
	shanghai := *london
	shanghai.Config = &shanghaiConfig
	blocks["shanghai"] = shanghai.ToBlock(nil)

	// a Tendermint chain, with the keys of the validator fixed
	key, err := crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	require.NoError(t, err)
	consensusKey, err := blst.SecretKeyFromHex("667e85b8b64622c4b8deadf59964e4c6ae38768a54dbbbc8bbd926777b896584")
	require.NoError(t, err)
	address := crypto.PubkeyToAddress(key.PublicKey)
	tendermint := tendermintGenesis(t, &params.Validator{
		Enode:         enode.NewV4(&key.PublicKey, net.ParseIP("127.0.0.1"), 30303, 30303).URLv4(),
		Treasury:      address,
		OracleAddress: address,
		BondedStake:   big.NewInt(100),
		ConsensusKey:  consensusKey.PublicKey().Marshal(),
	})
	require.NoError(t, tendermint.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))
	require.NoError(t, tendermint.SetBFT())
	db := rawdb.NewMemoryDatabase()
	block, err := tendermint.Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	require.NoError(t, err)
	blocks["tendermint"] = block
	return blocks
}

// The values were computed with the header before it had the fields of the Cancun fork (v1.13.0.0).
var goldenGenesisFingerprints = map[string]string{
	"developer":  "developer root=0xb22f4e04cf0a8473be604a280cdd97ab715e8d904e4beee6311cca72e6cf94f1 rlp=0x79fad4cc41e81fd52618b0d7ff850e6ae691e383a2f5363dc988a9728f62c88f hash=0x79fad4cc41e81fd52618b0d7ff850e6ae691e383a2f5363dc988a9728f62c88f",
	"goerli":     "goerli root=0xd3990b5fef9c627616c491e6614e3e019135500fbe8a39afd8fc589d94d8bdae rlp=0x42561b71295ef0bfdaffe0707490bf1f10fb3872a195e6907d9909dfad534a9f hash=0x42561b71295ef0bfdaffe0707490bf1f10fb3872a195e6907d9909dfad534a9f",
	"london":     "london root=0x750b392ad7854180709fce35f78f2ad405eceb8d35fa31524de95249f5173a18 rlp=0x336e2f53cb5c48e46bb52e607def2aabeb0db2488ba704004c376b31b8f5dd77 hash=0x336e2f53cb5c48e46bb52e607def2aabeb0db2488ba704004c376b31b8f5dd77",
	"mainnet":    "mainnet root=0x8a86f813842095aca9d1b021f31692e2f6c94c64df95ab07e9a8c532b4c6e610 rlp=0x60a23d7e3337a9e3694af178e629cbe07cf160af3eef711e7f1c9405f38c19ab hash=0x60a23d7e3337a9e3694af178e629cbe07cf160af3eef711e7f1c9405f38c19ab",
	"rinkeby":    "rinkeby root=0xd3990b5fef9c627616c491e6614e3e019135500fbe8a39afd8fc589d94d8bdae rlp=0x253cf7cefce33a408d3bb50ad9c6722fce4f4e12b55ce707f81f349a44d83b43 hash=0x253cf7cefce33a408d3bb50ad9c6722fce4f4e12b55ce707f81f349a44d83b43",
	"shanghai":   "shanghai root=0x750b392ad7854180709fce35f78f2ad405eceb8d35fa31524de95249f5173a18 rlp=0xe7c7233e5b3f73d25187312631c5c31e9814610057577e07504a198f7dc18c99 hash=0xe7c7233e5b3f73d25187312631c5c31e9814610057577e07504a198f7dc18c99",
	"sport":      "sport root=0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421 rlp=0xe6ff29360c8524bfc8a07a07f1804bc6a81643a3d00e9320686de4055f713c3b hash=0xe6ff29360c8524bfc8a07a07f1804bc6a81643a3d00e9320686de4055f713c3b",
	"tendermint": "tendermint root=0xb49ca82f0c1bbc685316b27e99c967e0d84e95205ce9f9d1f90d851cb1789b8f rlp=0x6ca4c368d9d42e22e27293dd545083aa3471855f669996cee5e85e9317473a07 hash=0x6ca4c368d9d42e22e27293dd545083aa3471855f669996cee5e85e9317473a07",
	"testnet":    "testnet root=0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421 rlp=0x853e0fbdc73a57c3f74b5716ce778fe0dd45025d00c3f016b9cc33bac7b0d92e hash=0x853e0fbdc73a57c3f74b5716ce778fe0dd45025d00c3f016b9cc33bac7b0d92e",
}

func TestGenesisWithoutCancunKeepsItsHash(t *testing.T) {
	blocks := goldenGenesisBlocks(t)
	var names []string
	for name := range blocks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := blocks[name].Header()
		encoded, err := rlp.EncodeToBytes(header)
		require.NoError(t, err)
		have := fmt.Sprintf("%s root=%s rlp=%s hash=%s", name, header.Root.Hex(), crypto.Keccak256Hash(encoded).Hex(), blocks[name].Hash().Hex())
		if want := goldenGenesisFingerprints[name]; have != want {
			t.Errorf("genesis %s changed:\nhave %s\nwant %s", name, have, want)
		}
	}
}
