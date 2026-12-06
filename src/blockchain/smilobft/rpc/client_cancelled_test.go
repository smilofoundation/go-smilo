package rpc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type hitService struct{ calls int32 }

func (s *hitService) Hit() int32 { return atomic.AddInt32(&s.calls, 1) }

// A call made with a context which is done already must not reach the server. The client chose at random
// between sending the request and returning the context's error, so the server ran calls (a transaction
// sent, say) whose caller had been told they were cancelled; and a caller could get a result back, which
// made ethclient's TestEthClient/TxInBlockInterrupted fail about once in 400 runs.
func TestCallWithDoneContextSendsNothing(t *testing.T) {
	server := NewServer()
	service := new(hitService)
	if err := server.RegisterName("hit", service); err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	client := DialInProc(server)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for i := 0; i < 300; i++ {
		var n int32
		if err := client.CallContext(ctx, &n, "hit_hit"); err != context.Canceled {
			t.Fatalf("CallContext with a cancelled context returned %v, want %v", err, context.Canceled)
		}
		batch := []BatchElem{{Method: "hit_hit", Result: new(int32)}}
		if err := client.BatchCallContext(ctx, batch); err != context.Canceled {
			t.Fatalf("BatchCallContext with a cancelled context returned %v, want %v", err, context.Canceled)
		}
	}

	// the server runs a request which was sent in its own goroutine: give it time
	time.Sleep(200 * time.Millisecond)
	if calls := atomic.LoadInt32(&service.calls); calls != 0 {
		t.Fatalf("the server ran %d calls made with a cancelled context, want 0", calls)
	}
}
