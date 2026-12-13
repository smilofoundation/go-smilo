package downloader

import (
	"testing"

	"github.com/ethereum/go-ethereum/common/prque"
)

// The timeout queue of concurrentFetch keeps the index of each request in a map, written by the callback of the queue. Popping an item
// calls the callback with the index -1: a `delete` BEFORE the pop leaves the entry with -1 (it "comes back"), and the late response
// of that request then removes the index -1 from the heap (a panic that stopped a sync of 11 million blocks). The order in
// concurrentFetch is: pop, then delete. This test pins the behaviour of the queue that makes that order necessary.
func TestTimeoutQueuePopWritesTheIndexBeforeTheDelete(t *testing.T) {
	ordering := make(map[string]int)
	timeouts := prque.New[int64, string](func(data string, index int) { ordering[data] = index })
	timeouts.Push("a", -1)
	timeouts.Push("b", -2)
	if got := ordering["a"]; got != 0 && got != 1 {
		t.Fatalf("the index of a request in the queue: %d", got)
	}

	// the wrong order: delete, then pop: the entry is back with -1
	delete(ordering, "a")
	timeouts.Pop()
	if index, live := ordering["a"]; !live || index != -1 {
		t.Fatalf("pop does not write -1 to the map any more (live %v index %d): the order in concurrentFetch may be relaxed", live, index)
	}

	// the right order: pop, then delete: no entry
	timeouts.Pop()
	delete(ordering, "b")
	if _, live := ordering["b"]; live {
		t.Fatal("a request which was popped and deleted is still tracked")
	}
}
