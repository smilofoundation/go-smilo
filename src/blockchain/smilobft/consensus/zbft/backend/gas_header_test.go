package backend

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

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
	chain, engine := newBlockChain(1)
	parent := chain.Genesis()
	block, err := makeBlockWithoutSeal(chain, engine, parent)
	require.NoError(t, err)
	block, err = engine.AddSeal(block)
	require.NoError(t, err)
	headertest.Rules(t, chain.Config(), parent.Header(), block.Header(), func(config *params.ChainConfig, header *types.Header) error {
		err := engine.VerifyHeader(withConfig{chain, config}, header, false)
		if errors.Is(err, errEmptyQuorumCertificate) {
			return nil
		}
		return err
	})
}
