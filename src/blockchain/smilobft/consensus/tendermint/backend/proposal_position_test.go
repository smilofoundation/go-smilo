package backend

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	seal, err := engine.Sign(types.SigHash(header).Bytes())
	require.NoError(t, err)
	require.NoError(t, types.WriteSeal(header, seal))
	block := unsealed.WithSeal(header)
	// not a block from the future
	time.Sleep(time.Duration(engine.config.BlockPeriod) * time.Second)
	verify := func() error {
		_, err := engine.VerifyProposal(*block)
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
