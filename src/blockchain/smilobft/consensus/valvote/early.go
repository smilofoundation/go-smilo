package valvote

import "bytes"

// maxEarly is how many messages of senders who are not validators yet are kept.
const maxEarly = 64

// Early keeps the consensus messages of the next height whose sender is not a validator yet. A validator which a vote adds
// is one from the next block on, and its messages can arrive before that block does; they would be lost, because the
// backend gives a message to the core once. It is for one goroutine.
type Early struct{ payloads [][]byte }

// Keep keeps the message; the oldest one goes when there are too many.
func (e *Early) Keep(payload []byte) {
	if len(e.payloads) >= maxEarly {
		e.payloads = e.payloads[1:]
	}
	e.payloads = append(e.payloads, bytes.Clone(payload))
}

// Take gives the kept messages and forgets them.
func (e *Early) Take() [][]byte {
	out := e.payloads
	e.payloads = nil
	return out
}
