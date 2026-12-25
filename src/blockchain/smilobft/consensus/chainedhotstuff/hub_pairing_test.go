package chainedhotstuff

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The hub hands a message and its sender to a host together: the host of a message is the one which sent it, whatever the other
// senders do at the same time. (Two channels, one for the message and one for the sender, paired them wrongly when two senders
// were between their two sends: the message was then from the wrong validator and the core dropped it, as a lost message.)
func TestHubPairsAMessageWithItsSender(t *testing.T) {
	h := newNetwork(t, 4)
	const each = 2000
	var wg sync.WaitGroup
	for from := 1; from <= 3; from++ {
		from := from
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				_ = h.deliver(from, h.addrs[0], []byte{byte(from)})
			}
		}()
	}
	wg.Wait()
	wrong, got := 0, 0
	for {
		select {
		case m := <-h.hosts[0].inbox:
			got++
			if m.from != h.addrs[int(m.data[0])] {
				wrong++
			}
			continue
		default:
		}
		break
	}
	require.Greater(t, got, 0)
	assert.Zero(t, wrong, "of %d messages", got)
}
