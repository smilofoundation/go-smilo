package chainedhotstuff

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
	s := newScene(t, 4)
	b := s.h.hosts[0].b
	chain := stubChain{h: s.rec.fakeHost}
	good := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	headertest.Rules(t, testChainConfig, s.h.genesis.Header(), good.Header(), func(config *params.ChainConfig, header *types.Header) error {
		return b.verifyHeader(withConfig{chain, config}, header, nil)
	})
}
