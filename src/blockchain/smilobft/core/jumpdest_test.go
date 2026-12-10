package core

import (
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// TestJumpDestCache checks that the shared JUMPDEST analysis cache returns what was stored for a
// code hash, in every shard, and that it is safe for concurrent use.
func TestJumpDestCache(t *testing.T) {
	cache := NewJumpDestCache()

	if _, ok := cache.Load(common.Hash{1}); ok {
		t.Fatal("empty cache returned a value")
	}
	for i := 0; i < 32; i++ {
		hash := common.Hash{byte(i)}
		cache.Store(hash, vm.BitVec{byte(i), 0xff})
	}
	for i := 0; i < 32; i++ {
		got, ok := cache.Load(common.Hash{byte(i)})
		if !ok || len(got) != 2 || got[0] != byte(i) || got[1] != 0xff {
			t.Fatalf("hash %d: got %v, %v", i, got, ok)
		}
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				hash := common.Hash{byte(g), byte(i)}
				cache.Store(hash, vm.BitVec{byte(i)})
				if v, ok := cache.Load(hash); ok && v[0] != byte(i) {
					t.Errorf("wrong value for %x", hash)
				}
			}
		}(g)
	}
	wg.Wait()
}
