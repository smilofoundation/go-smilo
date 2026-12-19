package raft

import (
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559/headertest"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// withConfig is the chain with another configuration.
type withConfig struct {
	stubChain
	config *params.ChainConfig
}

func (c withConfig) Config() *params.ChainConfig { return c.config }

// The gas limit, the gas used and the base fee of a header are bounded by its parent.
func TestVerifyHeaderGasAndBaseFee(t *testing.T) {
	b, c := oneMember(t)
	parent := c.head()
	good := signed(t, b, parent, nil)
	headertest.Rules(t, testChainConfig, parent.Header(), good.Header(), func(config *params.ChainConfig, header *types.Header) error {
		return b.verifyHeader(withConfig{stubChain{c: c}, config}, header, nil)
	})
}
