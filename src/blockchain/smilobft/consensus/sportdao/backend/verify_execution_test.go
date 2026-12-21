package backend

import (
	"crypto/ecdsa"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// newExecutionChain is a chain of one validator on which the key has funds. The Autonity contract is deployed with the
// first block.
func newExecutionChain(t *testing.T, key *ecdsa.PrivateKey) (*core.BlockChain, *Backend) {
	chain, engine, err := newBlockChainWithGenesis(1, func(genesis *core.Genesis) {
		genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
		genesis.GasLimit = 2 * reproposaltest.LogGas
		// the config of the tests is shared, so a copy of it
		config := *genesis.Config
		contract := *config.AutonityContractConfig
		contract.Deployer = common.Address{9}
		config.AutonityContractConfig = &contract
		genesis.Config = &config
	})
	require.NoError(t, err)
	return chain, engine
}

func seal(t *testing.T, engine *Backend, _ *types.Block, block *types.Block) *types.Block {
	sealed, err := engine.updateBlock(block)
	require.NoError(t, err)
	return sealed
}

// A validator votes only for a block which executes to what its header says: no node could import another one, and a
// quorum which committed it would fork its proposer off or stop the chain. From the first block on.
func TestVerifyExecutesTheProposal(t *testing.T) {
	key, _ := crypto.GenerateKey()
	chain, engine := newExecutionChain(t, key)
	parent := chain.Genesis()
	for number := 1; number <= 2; number++ {
		header := makeHeader(parent, engine.config)
		header.GasLimit = parent.GasLimit()
		require.NoError(t, engine.Prepare(chain, header))
		state, txs, receipts, err := reproposaltest.Execute(chain, header, parent.Header(), key, 1)
		require.NoError(t, err)
		unsealed, err := engine.Finalize(chain, header, state, txs, nil, receipts, nil)
		require.NoError(t, err)
		block := seal(t, engine, parent, unsealed)

		_, err = engine.Verify(block)
		require.NoError(t, err, "block %d as its proposer built it", number)

		for wrong, change := range map[string]func(h *types.Header){
			"invalid merkle root":       func(h *types.Header) { h.Root = common.Hash{1} },
			"invalid receipt root hash": func(h *types.Header) { h.ReceiptHash = common.Hash{1} },
			"invalid gas used":          func(h *types.Header) { h.GasUsed++ },
			"invalid bloom":             func(h *types.Header) { h.Bloom[0] ^= 1 },
		} {
			header := block.Header()
			change(header)
			bad := seal(t, engine, parent, types.NewBlockWithHeader(header).WithBody(*block.Body()))
			_, err := engine.Verify(bad)
			if assert.Error(t, err, "block %d: %s", number, wrong) {
				assert.Contains(t, err.Error(), wrong, "block %d", number)
			}
		}

		// the consensus of the one validator commits it, and the node imports it
		committed, err := engine.Seal(chain, unsealed, nil)
		require.NoError(t, err)
		_, err = chain.InsertChain(types.Blocks{committed})
		require.NoError(t, err, "a proposal which passes can be imported")
		parent = committed
		// the next block is one block period after this one, which was made now: it must not be in the future
		time.Sleep(time.Duration(engine.config.BlockPeriod+1) * time.Second)
	}
}

// A time which no clock reaches is in the future, also one which is negative as an int64: with such a block on the
// chain no later one could be made. The delay until the proposal is looked at again is a long one, not one in the past.
func TestProposalWithATimeNoClockReaches(t *testing.T) {
	key, _ := crypto.GenerateKey()
	chain, engine := newExecutionChain(t, key)
	parent := chain.Genesis()
	header := makeHeader(parent, engine.config)
	header.GasLimit = parent.GasLimit()
	require.NoError(t, engine.Prepare(chain, header))
	state, _, err := chain.StateAt(parent.Root())
	require.NoError(t, err)
	unsealed, err := engine.Finalize(chain, header, state, nil, nil, nil, nil)
	require.NoError(t, err)
	for _, at := range []uint64{1<<63 + 5, 1<<64 - 1} {
		header := unsealed.Header()
		header.Time = at
		block := seal(t, engine, parent, types.NewBlockWithHeader(header))
		assert.Equal(t, consensus.ErrFutureBlock, engine.VerifyHeader(chain, block.Header(), false), "time %d", at)
		delay, err := engine.Verify(block)
		assert.Equal(t, consensus.ErrFutureBlock, err, "time %d", at)
		assert.True(t, delay > 24*time.Hour, "time %d: %v", at, delay)
	}
}
