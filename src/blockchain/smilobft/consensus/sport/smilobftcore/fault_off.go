//go:build !faulty
// +build !faulty

package smilobftcore

import "go-smilo/src/blockchain/smilobft/consensus/sport"

// faults is empty outside of test builds.
type faults struct{}

func newFaults() faults { return faults{} }

func (c *core) proposesOutOfTurn() bool { return false }

func (c *core) answerWithRoundChange(*message) bool { return false }

func (c *core) proposalToSend(proposal sport.BlockProposal) sport.BlockProposal { return proposal }

// injectFault lets test builds tamper with outgoing consensus messages, see
// fault_on.go. Regular builds always send the message as it is.
func (c *core) injectFault(msg *message, payload []byte) ([]byte, bool) {
	return payload, true
}
