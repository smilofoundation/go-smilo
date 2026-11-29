//go:build !faulty
// +build !faulty

package smilobftcore

// injectFault lets test builds tamper with outgoing consensus messages, see
// fault_on.go. Regular builds always send the message as it is.
func (c *core) injectFault(msg *message, payload []byte) ([]byte, bool) {
	return payload, true
}
