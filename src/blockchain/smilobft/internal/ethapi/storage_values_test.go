package ethapi

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// storageBackendMock hands out a state with some storage set.
type storageBackendMock struct {
	*simBackendMock
	st *state.StateDB
}

func (b *storageBackendMock) StateAndHeaderByNumberOrHash(context.Context, rpc.BlockNumberOrHash) (vm.SmiloAPIState, *types.Header, error) {
	return b.st, b.base, nil
}

func TestGetStorageValues(t *testing.T) {
	var (
		addr1 = common.HexToAddress("0x1111")
		addr2 = common.HexToAddress("0x2222")
		slot0 = common.Hash{}
		slot1 = common.BigToHash(big.NewInt(1))
		slot2 = common.BigToHash(big.NewInt(2))
		val0  = common.BigToHash(big.NewInt(42))
		val1  = common.BigToHash(big.NewInt(100))
		val2  = common.BigToHash(big.NewInt(200))
	)
	st, _ := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	st.SetState(addr1, slot0, val0)
	st.SetState(addr1, slot1, val1)
	st.SetState(addr2, slot2, val2)
	api := NewBlockChainAPI(&storageBackendMock{simBackendMock: newSimBackendMock(true), st: st})
	latestBlock := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)
	latest := &latestBlock

	// Happy path: multiple addresses, multiple slots.
	result, err := api.GetStorageValues(context.Background(), map[common.Address][]common.Hash{
		addr1: {slot0, slot1},
		addr2: {slot2},
	}, latest)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 addresses in result, got %d", len(result))
	}
	if got := common.BytesToHash(result[addr1][0]); got != val0 {
		t.Errorf("addr1 slot0: want %x, got %x", val0, got)
	}
	if got := common.BytesToHash(result[addr1][1]); got != val1 {
		t.Errorf("addr1 slot1: want %x, got %x", val1, got)
	}
	if got := common.BytesToHash(result[addr2][0]); got != val2 {
		t.Errorf("addr2 slot2: want %x, got %x", val2, got)
	}

	// Missing slot returns zero.
	result, err = api.GetStorageValues(context.Background(), map[common.Address][]common.Hash{
		addr1: {common.HexToHash("0xff")},
	}, latest)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := common.BytesToHash(result[addr1][0]); got != (common.Hash{}) {
		t.Errorf("missing slot: want zero, got %x", got)
	}

	// Empty request returns error.
	if _, err = api.GetStorageValues(context.Background(), map[common.Address][]common.Hash{}, latest); err == nil {
		t.Fatal("expected error for empty request")
	}

	// Exceeding slot limit returns error.
	tooMany := make([]common.Hash, maxGetStorageSlots+1)
	for i := range tooMany {
		tooMany[i] = common.BigToHash(big.NewInt(int64(i)))
	}
	if _, err = api.GetStorageValues(context.Background(), map[common.Address][]common.Hash{addr1: tooMany}, latest); err == nil {
		t.Fatal("expected error for exceeding slot limit")
	}
}
