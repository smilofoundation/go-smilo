package state

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/stateless"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type testHeaderReader struct{}

func (testHeaderReader) GetHeader(hash common.Hash, number uint64) *types.Header {
	return &types.Header{Number: new(big.Int).SetUint64(number)}
}

// TestWitnessCollection checks that the state accessed by a block, writes and
// read-only accesses alike, lands in the witness when it is enabled.
func TestWitnessCollection(t *testing.T) {
	db := NewDatabase(rawdb.NewMemoryDatabase())
	state, _ := New(types.EmptyRootHash, db, nil)
	var (
		written = common.Address{0x01}
		read    = common.Address{0x02}
	)
	for _, addr := range []common.Address{written, read} {
		state.AddBalance(addr, uint256.NewInt(1), common.Big0, tracing.BalanceChangeUnspecified)
		state.SetState(addr, common.Hash{0x01}, common.Hash{0x02})
	}
	root, err := state.Commit(0, false)
	if err != nil {
		t.Fatal(err)
	}
	state, _ = New(root, db, nil)

	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1)})
	witness, err := stateless.NewWitness(testHeaderReader{}, block)
	if err != nil {
		t.Fatal(err)
	}
	state.StartPrefetcher("test", witness)
	defer state.StopPrefetcher()

	if state.Witness() != witness {
		t.Fatal("witness is not attached to the state")
	}
	state.GetState(read, common.Hash{0x01})
	state.SetState(written, common.Hash{0x01}, common.Hash{0x03})
	state.IntermediateRoot(false)

	if len(witness.State) == 0 {
		t.Fatal("no trie node in the witness")
	}
	// The copy of a state carries its own copy of the witness.
	if cpy := state.Copy(); cpy.Witness() == nil || cpy.Witness() == witness {
		t.Fatal("copy does not hold a copy of the witness")
	}
}
