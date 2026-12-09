package runtime

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// shanghaiConfig is a chain config of a chain which has the Shanghai fork at the given timestamp.
func shanghaiConfig(at uint64) *params.ChainConfig {
	cfg := *params.AllEthashProtocolChanges
	cfg.ShanghaiTime = &at
	cfg.BerlinBlock = big.NewInt(0) // the access list is a Berlin feature
	cfg.LondonBlock = big.NewInt(0) // the timestamp forks need London
	return &cfg
}

func newState() *state.StateDB {
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	return statedb
}

// PUSH0 (EIP-3855) is an instruction of Shanghai chains only: before the fork it is an invalid opcode.
func TestShanghaiPush0(t *testing.T) {
	// PUSH0 PUSH1 0 MSTORE PUSH1 32 PUSH1 0 RETURN: returns a word of zeros
	code := []byte{0x5f, 0x60, 0x00, 0x52, 0x60, 0x20, 0x60, 0x00, 0xf3}

	cfg := &Config{ChainConfig: shanghaiConfig(100), Time: big.NewInt(100), State: newState()}
	ret, _, err := Execute(code, nil, cfg, false)
	if err != nil {
		t.Fatalf("PUSH0 at the Shanghai fork: %v", err)
	}
	if len(ret) != 32 {
		t.Fatalf("PUSH0 at the Shanghai fork: returned %d bytes, want 32", len(ret))
	}

	cfg = &Config{ChainConfig: shanghaiConfig(100), Time: big.NewInt(99), State: newState()}
	if _, _, err := Execute(code, nil, cfg, false); err == nil {
		t.Fatal("PUSH0 before the Shanghai fork must be an invalid opcode")
	}

	// a chain with no Shanghai fork at all (every chain of go-smilo today)
	cfg = &Config{ChainConfig: params.AllEthashProtocolChanges, Time: big.NewInt(1 << 40), State: newState()}
	if _, _, err := Execute(code, nil, cfg, false); err == nil {
		t.Fatal("PUSH0 on a chain without the Shanghai fork must be an invalid opcode")
	}
}

// EIP-3651: the coinbase is warm from the start of the transaction on Shanghai chains.
func TestShanghaiWarmCoinbase(t *testing.T) {
	coinbase := common.HexToAddress("0xc0ffee")
	// the access list of the state, after the preparation, tells it without running code
	rules := shanghaiConfig(0).Rules(big.NewInt(1), false, 1)
	statedb := newState()
	statedb.Prepare(rules, common.Address{1}, coinbase, nil, nil, nil)
	if !statedb.AddressInAccessList(coinbase) {
		t.Fatal("the coinbase must be in the access list on a Shanghai chain")
	}
	before := shanghaiConfig(100)
	rules = before.Rules(big.NewInt(1), false, 1)
	statedb = newState()
	statedb.Prepare(rules, common.Address{1}, coinbase, nil, nil, nil)
	if statedb.AddressInAccessList(coinbase) {
		t.Fatal("the coinbase must not be in the access list before Shanghai")
	}
}
