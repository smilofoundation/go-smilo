package params

import (
	"bytes"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func chainedKeys(addrs []common.Address) map[common.Address]BLSKey {
	keys := map[common.Address]BLSKey{}
	for i, a := range addrs {
		keys[a] = BLSKey{Key: bytes.Repeat([]byte{byte(i + 1)}, 48), Proof: bytes.Repeat([]byte{byte(i + 1)}, 96)}
	}
	return keys
}

// The keys of the BLS certificates of Jolteon and chained HotStuff: one for each validator, none twice, none for a stranger.
func TestChainedBLSKeysCheck(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	check := map[string]func(keys map[common.Address]BLSKey) error{
		"jolteon": func(k map[common.Address]BLSKey) error {
			return (&JolteonConfig{Validators: addrs, BLSKeys: k}).Check()
		},
		"chainedhotstuff": func(k map[common.Address]BLSKey) error {
			return (&ChainedHotStuffConfig{Validators: addrs, BLSKeys: k}).Check()
		},
		"fasthotstuff": func(k map[common.Address]BLSKey) error {
			return (&FastHotStuffConfig{Validators: addrs, BLSKeys: k}).Check()
		},
		"monadbft": func(k map[common.Address]BLSKey) error {
			return (&MonadBFTConfig{Validators: addrs, BLSKeys: k}).Check()
		},
	}
	for name, f := range check {
		assert.NoError(t, f(nil), name)
		assert.NoError(t, f(chainedKeys(addrs)), name)
		keys := chainedKeys(addrs)
		delete(keys, addrs[0])
		assert.Error(t, f(keys), "%s: a validator without a key", name)
		keys = chainedKeys(addrs)
		keys[common.Address{9}] = keys[addrs[0]]
		assert.Error(t, f(keys), "%s: a key for a stranger", name)
		keys = chainedKeys(addrs)
		keys[addrs[1]] = keys[addrs[0]]
		assert.Error(t, f(keys), "%s: one key for two validators", name)
		keys = chainedKeys(addrs)
		keys[addrs[0]] = BLSKey{Key: hexutil.Bytes{1}}
		assert.Error(t, f(keys), "%s: no proof", name)
		keys = chainedKeys(addrs)
		keys[addrs[0]] = BLSKey{Key: []byte{1}, Proof: keys[addrs[0]].Proof}
		assert.Error(t, f(keys), "%s: a key which is not 48 bytes", name)
		keys = chainedKeys(addrs)
		keys[addrs[0]] = BLSKey{Key: keys[addrs[0]].Key, Proof: []byte{1}}
		assert.Error(t, f(keys), "%s: a proof which is not 96 bytes", name)
	}
}

func TestChainedBLSKeysAreNotWrittenWithoutThem(t *testing.T) {
	for _, c := range []interface{}{&JolteonConfig{Validators: []common.Address{{1}}}, &ChainedHotStuffConfig{Validators: []common.Address{{1}}}, &FastHotStuffConfig{Validators: []common.Address{{1}}}, &MonadBFTConfig{Validators: []common.Address{{1}}}} {
		data, err := json.Marshal(c)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "bls-keys")
	}
	var back JolteonConfig
	require.NoError(t, json.Unmarshal([]byte(`{"validators":["0x0100000000000000000000000000000000000000"],"bls-keys":{"0x0100000000000000000000000000000000000000":{"key":"0x01","proof":"0x02"}}}`), &back))
	assert.Len(t, back.BLSKeys, 1)
}

// The keys are of the genesis: a node which has them changed does not start on a chain which has blocks.
func TestChainedBLSKeysCannotChange(t *testing.T) {
	addrs := []common.Address{{1}, {2}, {3}, {4}}
	for _, engine := range []string{"jolteon", "chained", "fast", "monad"} {
		mk := func(keys map[common.Address]BLSKey) *ChainConfig {
			c := &ChainConfig{ChainID: big.NewInt(7)}
			switch engine {
			case "jolteon":
				c.Jolteon = &JolteonConfig{Validators: addrs, BLSKeys: keys}
			case "fast":
				c.FastHotStuff = &FastHotStuffConfig{Validators: addrs, BLSKeys: keys}
			case "monad":
				c.MonadBFT = &MonadBFTConfig{Validators: addrs, BLSKeys: keys}
			default:
				c.ChainedHotStuff = &ChainedHotStuffConfig{Validators: addrs, BLSKeys: keys}
			}
			return c
		}
		stored := mk(chainedKeys(addrs))
		assert.NoError(t, stored.CheckChainedBLSChange(mk(chainedKeys(addrs))), engine)
		assert.Error(t, stored.CheckChainedBLSChange(mk(nil)), "%s: the keys removed", engine)
		other := chainedKeys(addrs)
		other[addrs[0]] = BLSKey{Key: bytes.Repeat([]byte{9}, 48), Proof: bytes.Repeat([]byte{9}, 96)}
		assert.Error(t, stored.CheckChainedBLSChange(mk(other)), "%s: a key changed", engine)
		assert.Error(t, mk(nil).CheckChainedBLSChange(mk(chainedKeys(addrs))), "%s: keys added to a running chain", engine)
	}
}
