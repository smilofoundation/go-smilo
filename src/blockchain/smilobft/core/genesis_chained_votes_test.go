package core

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The validator votes of Jolteon, chained HotStuff, Fast-HotStuff and MonadBFT are of the genesis: a node which has blocks and is given another
// vote block or epoch, or none, does not start (a plain error: the new config is not written, and the chain is not rewound).
func TestSetupGenesisRefusesChangedChainedVoting(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	for _, engine := range []string{"jolteon", "chainedhotstuff", "fasthotstuff", "monadbft"} {
		mk := func(block *big.Int, epoch uint64) *Genesis {
			cfg := &params.ChainConfig{ChainID: big.NewInt(7), HomesteadBlock: big.NewInt(0)}
			switch engine {
			case "jolteon":
				cfg.Jolteon = &params.JolteonConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
			case "fasthotstuff":
				cfg.FastHotStuff = &params.FastHotStuffConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
			case "monadbft":
				cfg.MonadBFT = &params.MonadBFTConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
			default:
				cfg.ChainedHotStuff = &params.ChainedHotStuffConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
			}
			return &Genesis{Config: cfg, Difficulty: big.NewInt(1), GasLimit: 0x20000000}
		}
		db := rawdb.NewMemoryDatabase()
		block := mk(big.NewInt(5), 0).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		// the same setting, the default epoch written out: fine at any height
		_, _, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), mk(big.NewInt(5), 30000))
		require.NoError(t, err, engine)
		head := &types.Header{ParentHash: block.Hash(), Number: big.NewInt(1), Difficulty: big.NewInt(1), GasLimit: 0x20000000, Time: 1}
		rawdb.WriteHeader(db, head)
		rawdb.WriteHeadHeaderHash(db, head.Hash())
		_, _, err = SetupGenesisBlock(db, triedb.NewDatabase(db, nil), mk(big.NewInt(5), 30000))
		require.NoError(t, err, "%s: the same setting", engine)
		for name, other := range map[string]*Genesis{"another block": mk(big.NewInt(6), 0), "another epoch": mk(big.NewInt(5), 16), "no votes": mk(nil, 0)} {
			_, _, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), other)
			require.Error(t, err, "%s: %s", engine, name)
			var compat *params.ConfigCompatError
			assert.False(t, errors.As(err, &compat), "%s: %s: a compat error would be taken for a rewind", engine, name)
			assert.Contains(t, err.Error(), "validator-vote-block")
		}
	}
}
