package params

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func chainedWith(engine string, addrs []common.Address, block *big.Int, epoch uint64) *ChainConfig {
	c := &ChainConfig{ChainID: big.NewInt(1)}
	switch engine {
	case "jolteon":
		c.Jolteon = &JolteonConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
	case "fasthotstuff":
		c.FastHotStuff = &FastHotStuffConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
	case "monadbft":
		c.MonadBFT = &MonadBFTConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
	default:
		c.ChainedHotStuff = &ChainedHotStuffConfig{Validators: addrs, ValidatorVoteBlock: block, Epoch: epoch}
	}
	return c
}

func chainedCheck(c *ChainConfig) error {
	if c.Jolteon != nil {
		return c.Jolteon.Check()
	}
	if c.FastHotStuff != nil {
		return c.FastHotStuff.Check()
	}
	if c.MonadBFT != nil {
		return c.MonadBFT.Check()
	}
	return c.ChainedHotStuff.Check()
}

// The settings of the validator votes of Jolteon, chained HotStuff, Fast-HotStuff and MonadBFT: what Check accepts.
func TestChainedVotingCheck(t *testing.T) {
	four := []common.Address{{1}, {2}, {3}, {4}}
	for _, engine := range []string{"jolteon", "chainedhotstuff", "fasthotstuff", "monadbft"} {
		assert.NoError(t, chainedCheck(chainedWith(engine, four, nil, 0)), engine)
		if engine != "monadbft" { // the one engine which never ran with a single validator
			assert.NoError(t, chainedCheck(chainedWith(engine, four[:1], nil, 0)), "%s: one validator without votes stays valid", engine)
		}
		assert.NoError(t, chainedCheck(chainedWith(engine, four, big.NewInt(1), 0)), engine)
		assert.NoError(t, chainedCheck(chainedWith(engine, four, big.NewInt(5), MinChainedEpoch)), engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four, big.NewInt(5), MinChainedEpoch-1)), "%s: an epoch which is too short", engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four, big.NewInt(0), 0)), "%s: block 0", engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four, nil, 30)), "%s: an epoch without a vote block", engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four[:1], big.NewInt(1), 0)), "%s: votes of one validator", engine)
		// the number of the first checkpoint is computed in 64 bits: block + epoch must not wrap
		far := new(big.Int).Lsh(big.NewInt(1), 63)
		assert.Error(t, chainedCheck(chainedWith(engine, four, new(big.Int).Add(far, big.NewInt(8)), 1<<63)), "%s: a block and an epoch which wrap", engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four, far, 0)), "%s: a block of 2^63", engine)
		assert.Error(t, chainedCheck(chainedWith(engine, four, big.NewInt(1), 1<<62)), "%s: an epoch of 2^62", engine)
		assert.NoError(t, chainedCheck(chainedWith(engine, four, big.NewInt(1<<40), 1<<40)), "%s: large and sane", engine)
	}
}

// The setting is of the genesis: with blocks, a node which is given another does not start.
func TestChainedVotingChange(t *testing.T) {
	four := []common.Address{{1}, {2}, {3}, {4}}
	for _, engine := range []string{"jolteon", "chainedhotstuff", "fasthotstuff", "monadbft"} {
		stored := chainedWith(engine, four, big.NewInt(10), 0)
		assert.NoError(t, stored.CheckChainedVotingChange(chainedWith(engine, four, big.NewInt(10), 30000)), "%s: the default epoch written out", engine)
		assert.Error(t, stored.CheckChainedVotingChange(chainedWith(engine, four, big.NewInt(11), 0)), "%s: the block moved", engine)
		assert.Error(t, stored.CheckChainedVotingChange(chainedWith(engine, four, nil, 0)), "%s: the votes removed", engine)
		assert.Error(t, stored.CheckChainedVotingChange(chainedWith(engine, four, big.NewInt(10), 20)), "%s: the epoch changed", engine)
		assert.Error(t, chainedWith(engine, four, nil, 0).CheckChainedVotingChange(stored), "%s: votes added to a running chain", engine)
	}
	// the other engines have none
	assert.NoError(t, (&ChainConfig{QBFT: &QBFTConfig{}}).CheckChainedVotingChange(&ChainConfig{QBFT: &QBFTConfig{}}))
}

// A chain without votes writes the same config as before, and the engines' ValidatorVoting (sealed-chain rules) does not see them.
func TestChainedVotingJSON(t *testing.T) {
	for _, c := range []interface{}{&JolteonConfig{Validators: []common.Address{{1}}}, &ChainedHotStuffConfig{Validators: []common.Address{{1}}}, &FastHotStuffConfig{Validators: []common.Address{{1}}}, &MonadBFTConfig{Validators: []common.Address{{1}}}} {
		data, err := json.Marshal(c)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "validator-vote-block")
		assert.NotContains(t, string(data), "epoch")
	}
	c := chainedWith("jolteon", []common.Address{{1}, {2}, {3}, {4}}, big.NewInt(3), 16)
	block, epoch, ok := c.ChainedVoting()
	assert.True(t, ok)
	assert.Equal(t, int64(3), block.Int64())
	assert.Equal(t, uint64(16), epoch)
	_, _, ok = c.ValidatorVoting()
	assert.False(t, ok, "the sealed-chain rules are for the engines whose head is final")
	_, _, _ = (&ChainConfig{}).ChainedVoting()
	// the BLS check of the other form does not look at the votes
	b, _ := c.blsCertificates()
	assert.Nil(t, b)
}
