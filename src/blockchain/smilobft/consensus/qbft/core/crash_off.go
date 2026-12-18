//go:build !faulty

package core

// crashPoint is where the live tests end the process of a validator (a geth built with the tag faulty, crash_on.go).
func (c *core) crashPoint(uint64, uint64, uint64) {}
