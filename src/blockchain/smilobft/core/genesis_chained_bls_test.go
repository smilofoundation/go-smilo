package core

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The BLS keys of Jolteon and chained HotStuff are of the genesis: a node which has blocks and is given other keys does not start (a
// plain error: the new config is not written, and the chain is not rewound).
func TestSetupGenesisRefusesChangedChainedBLSKeys(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	keys := func(seed byte) map[common.Address]params.BLSKey {
		m := map[common.Address]params.BLSKey{}
		for i, a := range addrs {
			m[a] = params.BLSKey{Key: hexutil.Bytes{seed, byte(i)}, Proof: hexutil.Bytes{seed, byte(i), 1}}
		}
		return m
	}
	for _, engine := range []string{"jolteon", "chainedhotstuff", "fasthotstuff"} {
		mk := func(k map[common.Address]params.BLSKey) *Genesis {
			cfg := &params.ChainConfig{ChainID: big.NewInt(7), HomesteadBlock: big.NewInt(0)}
			switch engine {
			case "jolteon":
				cfg.Jolteon = &params.JolteonConfig{Validators: addrs, BLSKeys: k}
			case "fasthotstuff":
				cfg.FastHotStuff = &params.FastHotStuffConfig{Validators: addrs, BLSKeys: k}
			default:
				cfg.ChainedHotStuff = &params.ChainedHotStuffConfig{Validators: addrs, BLSKeys: k}
			}
			return &Genesis{Config: cfg, Difficulty: big.NewInt(1), GasLimit: 0x20000000}
		}
		db := rawdb.NewMemoryDatabase()
		g := mk(keys(1))
		block := g.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		// the same keys: fine at any height
		_, _, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), mk(keys(1)))
		require.NoError(t, err, engine)
		// a chain with a block
		head := &types.Header{ParentHash: block.Hash(), Number: big.NewInt(1), Difficulty: big.NewInt(1), GasLimit: 0x20000000, Time: 1}
		rawdb.WriteHeader(db, head)
		rawdb.WriteHeadHeaderHash(db, head.Hash())
		_, _, err = SetupGenesisBlock(db, triedb.NewDatabase(db, nil), mk(keys(1)))
		require.NoError(t, err, "%s: the same keys", engine)
		for name, other := range map[string]map[common.Address]params.BLSKey{"other keys": keys(2), "no keys": nil} {
			cfg, _, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), mk(other))
			require.Error(t, err, "%s: %s", engine, name)
			var compat *params.ConfigCompatError
			assert.False(t, errors.As(err, &compat), "%s: %s: a compat error would be taken for a rewind", engine, name)
			assert.Contains(t, err.Error(), "bls-keys")
			_ = cfg
			// and the stored config is the old one still
			stored := rawdb.ReadChainConfig(db, block.Hash())
			switch engine {
			case "jolteon":
				assert.Equal(t, keys(1), stored.Jolteon.BLSKeys, "the config of the chain was overwritten")
			case "fasthotstuff":
				assert.Equal(t, keys(1), stored.FastHotStuff.BLSKeys, "the config of the chain was overwritten")
			default:
				assert.Equal(t, keys(1), stored.ChainedHotStuff.BLSKeys, "the config of the chain was overwritten")
			}
		}
	}
}
