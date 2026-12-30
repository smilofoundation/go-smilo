//go:build !faulty

package core

import "go-smilo/src/blockchain/smilobft/consensus/istanbul"

// equivocate is where the live test makes a validator faulty (a geth built with the tag faulty, equivocate_on.go).
func (c *core) equivocate(uint64, istanbul.Proposal) {}
