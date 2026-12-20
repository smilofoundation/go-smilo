package backend

import (
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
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

// The proposal is refused when it is verified, before it is executed.
func TestVerifyProposalRefusesALondonBlockWithoutBaseFee(t *testing.T) {
	chain, engine := newBlockChain(1)
	genesis := chain.Genesis()
	unsealed, err := makeBlockWithoutSeal(chain, engine, genesis)
	require.NoError(t, err)
	block, err := engine.AddSeal(unsealed)
	require.NoError(t, err)
	// not a block from the future
	time.Sleep(time.Duration(engine.config.BlockPeriod) * time.Second)
	header := headertest.WithoutBaseFee(t, chain.Config(), genesis.Header(), block.Header())
	_, err = engine.VerifyProposal(block.WithSeal(header))
	headertest.CheckRefused(t, err)
}

// The batch of an import refuses a misread number too, not only core before it.
func TestVerifyHeadersRefusesAMisreadNumber(t *testing.T) {
	chain, engine := newBlockChain(1)
	genesis := chain.Genesis()
	for _, number := range []*big.Int{new(big.Int), new(big.Int).Lsh(big.NewInt(1), 64)} {
		header := genesis.Header()
		header.ParentHash = genesis.Hash()
		header.Number = number
		_, results := engine.VerifyHeaders(chain, []*types.Header{header}, []bool{true})
		err := <-results
		require.True(t, errors.Is(err, consensus.ErrInvalidNumber), "number %v: have %v", number, err)
	}
}
