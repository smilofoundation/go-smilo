package valvote

import (
	"bytes"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// What is kept at most of the messages of senders who are not validators yet: their number and their bytes. A proposal is
// at most 10 MiB, so the one of the first height of a new validator fits.
const (
	maxEarly      = 64
	maxEarlyBytes = 16 << 20
)

// Early keeps the consensus messages of the next height whose sender is not a validator yet. A validator which a vote adds
// is one from the next block on, and its messages can arrive before that block does; they would be lost, because the
// backend gives a message to the core once. Only signed messages of an address with an open vote to add it are kept
// (Joining): a node which anybody can reach keeps nothing for a stranger. It is for one goroutine.
type Early struct {
	payloads [][]byte
	size     int
}

// Keep keeps the message; the oldest ones go when there are too many, or too many bytes.
func (e *Early) Keep(payload []byte) {
	if len(payload) > maxEarlyBytes {
		return
	}
	for len(e.payloads) > 0 && (len(e.payloads) >= maxEarly || e.size+len(payload) > maxEarlyBytes) {
		e.size -= len(e.payloads[0])
		e.payloads[0] = nil
		e.payloads = e.payloads[1:]
	}
	e.payloads = append(e.payloads, bytes.Clone(payload))
	e.size += len(payload)
}

// Take gives the kept messages and forgets them.
func (e *Early) Take() [][]byte {
	out := e.payloads
	e.payloads, e.size = nil, 0
	return out
}

// Signed is true when signature over data is the one of signer.
func Signed(data, signature []byte, signer common.Address) bool {
	recovered, err := types.GetSignatureAddress(data, signature)
	return err == nil && recovered == signer
}

// Adding is true when there is an open vote to add the address: only such an address can be a validator after the next
// block.
func (s State) Adding(address common.Address) bool {
	for _, c := range s.Votes {
		if c.Add && c.Target == address {
			return true
		}
	}
	return false
}

// Joining is true when, after parent, there is an open vote to add the address.
func (v *Voting) Joining(chain HeaderReader, parent *types.Header, address common.Address) bool {
	if !v.Configured() || parent == nil {
		return false
	}
	state, err := v.At(chain, parent, nil)
	return err == nil && state.Adding(address)
}
