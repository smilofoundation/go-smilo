package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Only the next block of the chain may be voted for: with a quorum on a second
// block of a height which is decided already, the chain would fork.
func TestProposalMustExtendTheHead(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	require.NoError(t, err)
	genesis := chain.Genesis()
	unsealed, err := makeBlockWithoutSeal(chain, engine, genesis)
	require.NoError(t, err)
	block, err := engine.updateBlock(unsealed)
	require.NoError(t, err)
	verify := func() error {
		_, err := engine.Verify(block)
		return err
	}
	assert.NoError(t, verify(), "the next block")

	otherHeader := genesis.Header()
	otherHeader.GasLimit++
	for name, head := range map[string]*types.Block{
		"a block which is on the chain already":     block,
		"another block at the height of the parent": types.NewBlockWithHeader(otherHeader),
	} {
		head := head
		engine.currentBlock = func() *types.Block { return head }
		assert.Equal(t, errProposalNotOnHead, verify(), name)
	}
}

// The hash of a block does not cover its body: a proposal with another body than the one of the header is refused.
func TestProposalBodyMustMatchHeader(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	require.NoError(t, err)
	unsealed, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	require.NoError(t, err)
	block, err := engine.updateBlock(unsealed)
	require.NoError(t, err)
	other := block.WithBody(types.Body{Withdrawals: []*types.Withdrawal{{Index: 1}}})
	require.Equal(t, block.Hash(), other.Hash())
	_, err = engine.Verify(other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "body")
	_, err = engine.Verify(block)
	assert.NoError(t, err, "the block itself")
}
