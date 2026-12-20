package backend

import (
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559/headertest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// withConfig is the chain with another configuration.
type withConfig struct {
	*core.BlockChain
	config *params.ChainConfig
}

func (c withConfig) Config() *params.ChainConfig { return c.config }

// The gas limit, the gas used and the base fee of a header are bounded by its parent.
func TestVerifyHeaderGasAndBaseFee(t *testing.T) {
	c := newChain(t, 4)
	parent := c.chain.Genesis()
	block := c.next(t, parent)
	good := sealed(t, block, c.seals(block, 0, 0, 1, 2), 0)
	headertest.Rules(t, c.chain.Config(), parent.Header(), good.Header(), func(config *params.ChainConfig, header *types.Header) error {
		return c.engine.VerifyHeader(withConfig{c.chain, config}, header, true)
	})
}

// The proposal is refused when it is verified, before it is executed.
func TestVerifyRefusesALondonProposalWithoutBaseFee(t *testing.T) {
	c := newChain(t, 4)
	genesis := c.chain.Genesis()
	block := c.next(t, genesis)
	header := headertest.WithoutBaseFee(t, c.chain.Config(), genesis.Header(), block.Header())
	_, err := c.engine.Verify(block.WithSeal(header))
	headertest.CheckRefused(t, err)
}
