//go:build !faulty

package chainedhotstuff

// faultKit is where a validator is made faulty for the live tests (fault_on.go, a geth built with the tag faulty). In a
// release build it is nothing.
type faultKit struct{}

func newFaultKit() faultKit { return faultKit{} }

// outgoing is what this validator sends in place of v: v itself, here.
func (c *Core) outgoing(code uint8, v interface{}) (interface{}, bool) { return v, true }
