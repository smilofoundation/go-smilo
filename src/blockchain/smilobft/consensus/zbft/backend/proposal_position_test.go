package backend

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/common"
)

// Only the next block of the chain may be voted for: with a quorum on a second
// block of a height which is decided already, the chain would fork.
func TestProposalMustExtendTheHead(t *testing.T) {
	chain, engine := newBlockChain(1)
	genesis := chain.Genesis()
	unsealed, err := makeBlockWithoutSeal(chain, engine, genesis)
	require.NoError(t, err)
	block, err := engine.AddSeal(unsealed)
	require.NoError(t, err)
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
// (ErrAlreadyHaveBlock); interface{} other error with a quorum of precommits is a fatal safety error, which stops the
// node.
func TestProposalOfABlockOfTheChainIsAnAlreadyKnownBlock(t *testing.T) {
	chain, engine := newBlockChain(1)
	unsealed, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	require.NoError(t, err)
	block, err := engine.AddSeal(unsealed)
	require.NoError(t, err)
	time.Sleep(time.Duration(engine.config.BlockPeriod) * time.Second)

	_, err = engine.VerifyProposal(block)
	require.NoError(t, err, "the next block, not in the chain yet")

	// the committed block is put in the chain the way the other tests of the engine do
	// the quorum certificate is not verified when a block is written to the chain
	committed := block.Header()
	committee, err := chain.CommitteeByHeight(1)
	require.NoError(t, err)
	certificate := &types.AggregateSignature{Signature: engine.Sign(common.Hash{}).(*blst.BlsSignature), Signers: types.NewSigners(1)}
	certificate.Signers.AddSigner(&committee.Members[0])
	committed.QuorumCertificate = certificate
	block = block.WithSeal(committed)
	state, privateState, err := chain.State()
	require.NoError(t, err)
	_, err = chain.WriteBlockAndSetHead(block, nil, nil, state, privateState, false, nil)
	require.NoError(t, err)
	require.True(t, chain.HasHeader(block.Hash(), block.NumberU64()))

	_, err = engine.VerifyProposal(block)
	assert.Equal(t, constants.ErrAlreadyHaveBlock, err)
}
