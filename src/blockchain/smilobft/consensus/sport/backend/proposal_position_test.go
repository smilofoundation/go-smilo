package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A speaker must not get votes for anything but the next block of the chain: with
// a quorum on a second block of an old height, the chain would fork.
func TestVerifyRefusesBlocksOffTheHead(t *testing.T) {
	chain, engine, keys := newLotteryChain(t, 4)
	genesis := chain.Genesis()
	head := commit(t, chain, keys, sealedBlock(t, chain, engine, genesis))

	header := makeBlockWithoutSeal(chain, engine, genesis).Header()
	header.Extra[0] = 1
	sibling, err := engine.updateBlock(genesis.Header(), types.NewBlockWithHeader(header))
	require.NoError(t, err)
	require.NotEqual(t, head.Hash(), sibling.Hash())

	_, err = engine.Verify(sibling)
	assert.Equal(t, errProposalNotOnHead, err, "a second block for the height of the head")
	_, err = engine.Verify(head)
	assert.Equal(t, errProposalNotOnHead, err, "a block which is on the chain already")

	_, err = engine.Verify(sealedBlock(t, chain, engine, head))
	assert.NoError(t, err, "the next block")
}

// The hash of a block does not cover its body: a proposal with another body than the one of the header is refused.
func TestProposalBodyMustMatchHeader(t *testing.T) {
	chain, engine, _ := newLotteryChain(t, 4)
	genesis := chain.Genesis()
	block, err := engine.updateBlock(genesis.Header(), makeBlockWithoutSeal(chain, engine, genesis))
	require.NoError(t, err)
	other := block.WithBody(types.Body{Withdrawals: []*types.Withdrawal{{Index: 1}}})
	require.Equal(t, block.Hash(), other.Hash())
	_, err = engine.Verify(other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "body")
	_, err = engine.Verify(block)
	assert.NoError(t, err, "the block itself")
}
