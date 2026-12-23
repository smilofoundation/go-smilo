//go:build !faulty

package core

// faultKit is where a validator is made faulty for the live tests (fault_on.go, a geth built with the tag faulty). In a
// release build it is nothing.
type faultKit struct{}

func newFaultKit() faultKit { return faultKit{} }

// outgoing is what this validator sends in place of msg: msg itself, here.
func (c *core) outgoing(msg *message, seal []byte) (*message, []byte, bool) { return msg, seal, true }
