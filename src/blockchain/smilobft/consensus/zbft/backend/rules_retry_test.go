package backend

import "testing"

// A proof which could not be sent is looked at again in the next passes, a few times, and then given up on (the engine must not stop at it).
func TestHoldForRetry(t *testing.T) {
	sb := &Backend{}
	if sb.holdForRetry(10) {
		t.Fatal("nothing failed: the height is done")
	}
	for i := 1; i < maxSendRetries; i++ {
		sb.sendFailed = true
		if !sb.holdForRetry(10) {
			t.Fatalf("failure %d of the height 10 must hold it", i)
		}
	}
	sb.sendFailed = true
	if sb.holdForRetry(10) {
		t.Fatal("the failure number maxSendRetries gives the height up")
	}
	// another height starts its own count, and a pass with no failure resets it
	sb.sendFailed = true
	if !sb.holdForRetry(11) || sb.failCount != 1 {
		t.Fatalf("height 11 failed once: held, count 1 (count %d)", sb.failCount)
	}
	if sb.holdForRetry(11) || sb.failCount != 0 {
		t.Fatal("a pass without a failure resets the count")
	}
}
