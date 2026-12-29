package params

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLeaderReputationCheck(t *testing.T) {
	ok := func(r *LeaderReputation, n int) { assert.NoError(t, r.Check("x", n), "%+v %d", r, n) }
	bad := func(r *LeaderReputation, n int, why string) {
		err := r.Check("x", n)
		require.Error(t, err, "%+v %d", r, n)
		assert.Contains(t, err.Error(), why)
	}
	ok(nil, 4)
	ok(&LeaderReputation{}, 4)
	ok(&LeaderReputation{Window: 12}, 4)
	ok(&LeaderReputation{Window: 8}, 2)
	ok(&LeaderReputation{Window: 12, ActiveWeight: 5, InactiveWeight: 5}, 4)
	ok(&LeaderReputation{Window: MaxReputationWindow}, 4)
	bad(&LeaderReputation{Window: 7}, 4, "out of range")
	bad(&LeaderReputation{Window: MaxReputationWindow + 1}, 4, "out of range")
	bad(&LeaderReputation{Window: 8}, 1, "at least two validators")
	bad(&LeaderReputation{Window: 11}, 4, "too short")
	bad(&LeaderReputation{Window: 12, ActiveWeight: MaxReputationWeight + 1}, 4, "at most")
	bad(&LeaderReputation{Window: 12, ActiveWeight: 1, InactiveWeight: 5}, 4, "below")
	bad(&LeaderReputation{Window: 12, InactiveWeight: 11}, 4, "below") // the default of active is 10
}

func TestLeaderReputationInTheEngineConfigs(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	rep := &LeaderReputation{Window: 12}
	assert.NoError(t, (&JolteonConfig{Validators: addrs, LeaderReputation: rep}).Check())
	assert.NoError(t, (&ChainedHotStuffConfig{Validators: addrs, LeaderReputation: rep}).Check())
	assert.NoError(t, (&FastHotStuffConfig{Validators: addrs, LeaderReputation: rep}).Check())
	assert.NoError(t, (&MonadBFTConfig{Validators: addrs, LeaderReputation: rep}).Check())
	short := &LeaderReputation{Window: 8}
	assert.Error(t, (&JolteonConfig{Validators: addrs, LeaderReputation: short}).Check())
	assert.Error(t, (&ChainedHotStuffConfig{Validators: addrs, LeaderReputation: short}).Check())
	assert.Error(t, (&FastHotStuffConfig{Validators: addrs, LeaderReputation: short}).Check())
	assert.Error(t, (&MonadBFTConfig{Validators: addrs, LeaderReputation: short}).Check())
	assert.Error(t, (&FastHotStuffConfig{Validators: addrs[:1], LeaderReputation: rep}).Check())
	// one validator
	assert.Error(t, (&JolteonConfig{Validators: addrs[:1], LeaderReputation: rep}).Check())
	assert.NoError(t, (&JolteonConfig{Validators: addrs[:1]}).Check())
}

func TestLeaderReputationJSON(t *testing.T) {
	var c JolteonConfig
	require.NoError(t, json.Unmarshal([]byte(`{"validators":[],"leader-reputation":{"window":16,"active-weight":7}}`), &c))
	require.NotNil(t, c.LeaderReputation)
	assert.Equal(t, uint64(16), c.LeaderReputation.Window)
	assert.Equal(t, uint64(7), c.LeaderReputation.ActiveWeight)
	assert.Zero(t, c.LeaderReputation.InactiveWeight)
	out, err := json.Marshal(&JolteonConfig{})
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(out), "leader-reputation"), "not written without it: %s", out)
	out, err = json.Marshal(&ChainedHotStuffConfig{LeaderReputation: &LeaderReputation{Window: 9}})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"leader-reputation":{"window":9}`)
}

func TestLeaderReputationCannotChange(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	for _, engine := range []string{"jolteon", "chained", "fast", "monad", "other"} {
		mk := func(r *LeaderReputation) *ChainConfig {
			c := &ChainConfig{ChainID: big.NewInt(7)}
			switch engine {
			case "jolteon":
				c.Jolteon = &JolteonConfig{Validators: addrs, LeaderReputation: r}
			case "chained":
				c.ChainedHotStuff = &ChainedHotStuffConfig{Validators: addrs, LeaderReputation: r}
			case "fast":
				c.FastHotStuff = &FastHotStuffConfig{Validators: addrs, LeaderReputation: r}
			case "monad":
				c.MonadBFT = &MonadBFTConfig{Validators: addrs, LeaderReputation: r}
			default:
				c.Raft = &RaftConfig{}
			}
			return c
		}
		if engine == "other" {
			assert.NoError(t, mk(nil).CheckLeaderReputationChange(mk(nil)))
			assert.Nil(t, mk(nil).ChainedReputation())
			continue
		}
		r := &LeaderReputation{Window: 12}
		stored := mk(r)
		assert.NoError(t, stored.CheckLeaderReputationChange(mk(&LeaderReputation{Window: 12})), engine)
		assert.NoError(t, stored.CheckLeaderReputationChange(mk(&LeaderReputation{Window: 12, ActiveWeight: 10, InactiveWeight: 1})), "%s: the defaults written out", engine)
		assert.Error(t, stored.CheckLeaderReputationChange(mk(nil)), "%s: removed", engine)
		assert.Error(t, mk(nil).CheckLeaderReputationChange(stored), "%s: added to a running chain", engine)
		assert.Error(t, stored.CheckLeaderReputationChange(mk(&LeaderReputation{Window: 16})), "%s: window", engine)
		assert.Error(t, stored.CheckLeaderReputationChange(mk(&LeaderReputation{Window: 12, ActiveWeight: 20})), "%s: weight", engine)
		assert.NoError(t, mk(nil).CheckLeaderReputationChange(mk(&LeaderReputation{})), "%s: a window of 0 is none", engine)
		assert.Equal(t, uint64(12), stored.ChainedReputation().Window)
	}
}
