package beacon

import (
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestWrapOnlyWithATerminalTotalDifficulty(t *testing.T) {
	engine := ethash.NewFaker()

	// A chain without a terminal total difficulty (every chain of go-smilo) keeps its engine.
	plain := &params.ChainConfig{ChainID: big.NewInt(1)}
	if got := Wrap(plain, engine); got != engine {
		t.Fatalf("a chain without a terminal total difficulty must keep its engine, got %T", got)
	}
	// With one the engine is wrapped, once.
	ttd := &params.ChainConfig{ChainID: big.NewInt(1), TerminalTotalDifficulty: big.NewInt(100)}
	wrapped := Wrap(ttd, engine)
	b, ok := wrapped.(*Beacon)
	if !ok {
		t.Fatalf("expected a beacon engine, got %T", wrapped)
	}
	if b.InnerEngine() != engine {
		t.Fatal("the beacon engine does not wrap the given engine")
	}
	if again := Wrap(ttd, wrapped); again != wrapped {
		t.Fatal("a beacon engine must not be wrapped again")
	}
}

func TestIsPoSHeader(t *testing.T) {
	b := New(ethash.NewFaker())
	if b.IsPoSHeader(&types.Header{Difficulty: big.NewInt(1)}) {
		t.Fatal("a header with difficulty 1 is not a proof-of-stake header")
	}
	if !b.IsPoSHeader(&types.Header{Difficulty: big.NewInt(0)}) {
		t.Fatal("a header with difficulty 0 is a proof-of-stake header")
	}
}

func TestSealOfAProofOfStakeBlockIsRefused(t *testing.T) {
	b := New(ethash.NewFaker())
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(0)})
	if _, err := b.Seal(nil, block, nil); err == nil {
		t.Fatal("the beacon engine must not seal a block of the proof-of-stake stage")
	}
}

// epochEngine is an engine with epochs, like Tendermint.
type epochEngine struct {
	consensus.Engine
	consensus.EpochEngine
}

func TestCanWrapRefusesTheEnginesWithEpochs(t *testing.T) {
	if !CanWrap(ethash.NewFaker()) {
		t.Fatal("ethash can be wrapped")
	}
	if CanWrap(&epochEngine{}) {
		t.Fatal("an engine with epochs must not be wrapped: the wrapper does not forward FinalizeEpoch")
	}
	ttd := &params.ChainConfig{ChainID: big.NewInt(1), TerminalTotalDifficulty: big.NewInt(100)}
	e := &epochEngine{}
	if got := Wrap(ttd, e); got != consensus.Engine(e) {
		t.Fatal("Wrap must return an engine with epochs as it is")
	}
}
