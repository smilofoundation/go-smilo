//go:build faulty
// +build faulty

// This file turns a node into a byzantine one for the regression tests. It is only
// compiled with "-tags faulty" and must never be part of a release build.

package smilobftcore

import (
	"fmt"
	"math/rand"
)

// Faulty behaviours, selected with --smilobft.faultymode. The numbering follows
// the one used by the regression test suite.
const (
	FaultyDisabled     uint64 = iota // behave honestly
	FaultyRandom                     // tamper with every message, picking an attack at random
	FaultyNotBroadcast               // never send consensus messages
	FaultySendWrongMsg               // send the message under the wrong message code
	FaultyModifySig                  // send the message with a broken signature
)

var faultyMode = FaultyDisabled

// SetFaultyMode selects the faulty behaviour. It has to be called before the
// consensus engine is started.
func SetFaultyMode(mode uint64) error {
	if mode > FaultyModifySig {
		return fmt.Errorf("unsupported faulty mode %d", mode)
	}
	faultyMode = mode
	return nil
}

// injectFault returns the payload to broadcast instead of the honest one, or false
// when nothing has to be sent at all.
func (c *core) injectFault(msg *message, payload []byte) ([]byte, bool) {
	mode := faultyMode
	if mode == FaultyRandom {
		// A random attack, never honest behaviour: the tests rely on faulty nodes
		// not contributing to any quorum.
		mode = FaultyNotBroadcast + uint64(rand.Intn(3))
	}
	switch mode {
	case FaultyDisabled:
		return payload, true
	case FaultySendWrongMsg:
		wrong := *msg
		wrong.Code = (msg.Code + 1 + uint64(rand.Intn(3))) % (msgRoundChange + 1)
		data, err := wrong.PayloadNoSig()
		if err == nil {
			wrong.Signature, err = c.backend.Sign(data)
		}
		if err == nil {
			data, err = wrong.Payload()
		}
		if err != nil {
			c.logger.Error("Faulty node failed to build a wrong message", "err", err)
			return nil, false
		}
		c.logger.Warn("Faulty node sends a message with the wrong code", "code", msg.Code, "sent", wrong.Code)
		return data, true
	case FaultyModifySig:
		wrong := *msg
		wrong.Signature = make([]byte, len(msg.Signature))
		rand.Read(wrong.Signature)
		data, err := wrong.Payload()
		if err != nil {
			c.logger.Error("Faulty node failed to build a badly signed message", "err", err)
			return nil, false
		}
		c.logger.Warn("Faulty node sends a message with a broken signature", "code", msg.Code)
		return data, true
	default:
		c.logger.Warn("Faulty node drops a message", "code", msg.Code)
		return nil, false
	}
}
