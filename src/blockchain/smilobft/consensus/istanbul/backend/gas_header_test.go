package backend

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559/headertest"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The gas limit, the gas used and the base fee of a header are bounded by its parent.
func TestVerifyHeaderGasAndBaseFee(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	require.NoError(t, err)
	parent := chain.Genesis()
	block, err := makeBlock(chain, engine, parent)
	require.NoError(t, err)
	headertest.Rules(t, chain.Config(), parent.Header(), block.Header(), func(config *params.ChainConfig, header *types.Header) error {
		err := engine.VerifyHeader(&cancunChain{ChainReader: consensus.ToChainReader(chain), config: config}, header, false)
		if errors.Is(err, types.ErrEmptyCommittedSeals) {
			return nil
		}
		return err
	})
}

// The coinbase gets the block reward: it is the proposer which signs the block.
func TestVerifyHeaderCoinbaseIsTheSigner(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	require.NoError(t, err)
	verify := func(change func(h *types.Header)) error {
		block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
		require.NoError(t, err)
		header := block.Header()
		change(header)
		sealed, err := engine.updateBlock(types.NewBlockWithHeader(header))
		require.NoError(t, err)
		return engine.VerifyHeader(chain, sealed.Header(), false)
	}
	require.True(t, errors.Is(verify(func(*types.Header) {}), types.ErrEmptyCommittedSeals), "types.ErrEmptyCommittedSeals")
	require.True(t, errors.Is(verify(func(h *types.Header) { h.Coinbase = common.Address{0xbe, 0xef} }), errInvalidCoinbase), "errInvalidCoinbase")
	require.True(t, errors.Is(verify(func(h *types.Header) { h.Coinbase = common.Address{} }), errInvalidCoinbase), "errInvalidCoinbase")
}

// The proposal is refused when it is verified, before it is executed.
func TestVerifyRefusesALondonProposalWithoutBaseFee(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	chain, engine := newExecutionChain(t, key)
	parent := chain.Genesis()
	unsealed, err := makeBlockWithoutSeal(chain, engine, parent)
	require.NoError(t, err)
	block := seal(t, engine, parent, unsealed)
	header := headertest.WithoutBaseFee(t, chain.Config(), parent.Header(), block.Header())
	_, err = engine.Verify(seal(t, engine, parent, block.WithSeal(header)))
	headertest.CheckRefused(t, err)
}
