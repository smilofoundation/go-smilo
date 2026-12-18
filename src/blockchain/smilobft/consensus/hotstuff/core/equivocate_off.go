//go:build !faulty

package core

import "go-smilo/src/blockchain/smilobft/consensus/istanbul"

// equivocate is where the live test makes a leader faulty (a geth built with the tag faulty, equivocate_on.go).
func (c *core) equivocate(istanbul.Proposal) {}
