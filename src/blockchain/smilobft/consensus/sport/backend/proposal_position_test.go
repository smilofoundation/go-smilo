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
