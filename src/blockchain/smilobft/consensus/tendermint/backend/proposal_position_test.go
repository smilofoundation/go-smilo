package backend

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Only the next block of the chain may be voted for: with a quorum on a second
// block of a height which is decided already, the chain would fork.
func TestProposalMustExtendTheHead(t *testing.T) {
	chain, engine := newBlockChain(1)
	genesis := chain.Genesis()
	unsealed, err := makeBlockWithoutSeal(chain, engine, genesis)
	require.NoError(t, err)
	header := unsealed.Header()
	seal, _ := engine.Sign(types.SigHash(header))
	require.NoError(t, types.WriteSeal(header, seal))
	block := unsealed.WithSeal(header)
	// not a block from the future
	time.Sleep(time.Duration(engine.config.BlockPeriod) * time.Second)
	verify := func() error {
		_, err := engine.VerifyProposal(block)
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

// A proposal for a block which the chain has already is not a fault: other peers reached the quorum on it before
// this node verified it, and the block came over the network. The core takes the height as decided
// (ErrAlreadyHaveBlock); any other error with a quorum of precommits is a fatal safety error, which stops the
// node.
func TestProposalOfABlockOfTheChainIsAnAlreadyKnownBlock(t *testing.T) {
	chain, engine := newBlockChain(1)
	unsealed, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	require.NoError(t, err)
	header := unsealed.Header()
	seal, _ := engine.Sign(types.SigHash(header))
	require.NoError(t, types.WriteSeal(header, seal))
	block := unsealed.WithSeal(header)
	time.Sleep(time.Duration(engine.config.BlockPeriod) * time.Second)

	_, err = engine.VerifyProposal(block)
	require.NoError(t, err, "the next block, not in the chain yet")

	// the committed block is put in the chain the way the other tests of the engine do
	committedSeal, _ := engine.Sign(message.PrepareCommittedSeal(block.Hash(), 0, block.Number()))
	committed := block.Header()
	require.NoError(t, types.WriteCommittedSeals(committed, [][]byte{committedSeal}))
	block = block.WithSeal(committed)
	state, privateState, err := chain.State()
	require.NoError(t, err)
	_, err = chain.WriteBlockWithState(block, nil, nil, state, privateState, false)
	require.NoError(t, err)
	require.True(t, chain.HasHeader(block.Hash(), block.NumberU64()))

	_, err = engine.VerifyProposal(block)
	assert.Equal(t, constants.ErrAlreadyHaveBlock, err)
}
