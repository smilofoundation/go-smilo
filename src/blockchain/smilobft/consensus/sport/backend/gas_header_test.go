package backend

import (
	"errors"
	"go-smilo/src/blockchain/smilobft/core"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559/headertest"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The gas limit, the gas used and the base fee of a header are bounded by its parent.
func TestVerifyHeaderGasAndBaseFee(t *testing.T) {
	chain, engine := newBlockChain(1)
	parent := chain.Genesis()
	good := makeBlock(chain, engine, parent).Header()
	headertest.Rules(t, chain.Config(), parent.Header(), good, func(config *params.ChainConfig, header *types.Header) error {
		err := engine.VerifyHeader(&cancunChain{ChainReader: consensus.ToChainReader(chain), config: config}, header, false)
		if errors.Is(err, errEmptyCommittedSeals) {
			return nil
		}
		return err
	})
}

// A proposal of a London chain without a base fee is refused before it is executed: the state transition panics on it.
func TestVerifyRefusesALondonProposalWithoutBaseFee(t *testing.T) {
	key, _ := crypto.GenerateKey()
	// the sender pays the base fee of the London block
	chain, engine := newBlockChainOf(1, func(genesis *core.Genesis) {
		genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
	})
	berlin, london := chain.Config().BerlinBlock, chain.Config().LondonBlock
	defer func() { chain.Config().BerlinBlock, chain.Config().LondonBlock = berlin, london }()
	// the config of the tests is shared: London from block 1 while this test runs
	chain.Config().BerlinBlock, chain.Config().LondonBlock = big.NewInt(0), big.NewInt(1)

	parent := chain.Genesis()
	header := makeHeader(parent, engine.config)
	header.Coinbase = rewardAddress
	header.GasLimit = parent.GasLimit() * params.ElasticityMultiplier
	header.BaseFee = big.NewInt(params.InitialBaseFee)
	require.NoError(t, engine.Prepare(chain, header))
	state, txs, receipts, err := reproposaltest.Execute(chain, header, parent.Header(), key, 1)
	require.NoError(t, err)
	unsealed, err := engine.Finalize(chain, header, state, txs, nil, receipts, nil)
	require.NoError(t, err)
	_, err = engine.Verify(seal(t, engine, parent, unsealed))
	require.NoError(t, err, "the proposal as its proposer built it")

	bad := unsealed.Header()
	bad.BaseFee = nil
	_, err = engine.Verify(seal(t, engine, parent, types.NewBlockWithHeader(bad).WithBody(*unsealed.Body())))
	require.Error(t, err)
	require.Contains(t, err.Error(), "header is missing baseFee")
}

// The coinbase gets the block reward, and nothing is minted for the zero address. Another address than the signer
// is taken: a vote writes its candidate there.
func TestVerifyHeaderCoinbaseIsNotZero(t *testing.T) {
	chain, engine := newBlockChain(1)
	parent := chain.Genesis()
	verify := func(coinbase common.Address) error {
		header := makeBlockWithoutSeal(chain, engine, parent).Header()
		header.Coinbase = coinbase
		return engine.VerifyHeader(chain, seal(t, engine, parent, types.NewBlockWithHeader(header)).Header(), false)
	}
	require.True(t, errors.Is(verify(common.Address{}), errInvalidCoinbase), "errInvalidCoinbase")
	require.True(t, errors.Is(verify(common.Address{0xbe, 0xef}), errEmptyCommittedSeals), "errEmptyCommittedSeals")
}

// A vote for the zero address is not proposed: the header would not be valid.
func TestPrepareDoesNotVoteForTheZeroAddress(t *testing.T) {
	chain, engine := newBlockChain(1)
	started := engine.coreStarted
	engine.coreStarted = false // the minimum funds of a candidate are not checked then: nothing else skips it
	defer func() { engine.coreStarted = started }()
	engine.candidates[common.Address{}] = true

	header := makeHeader(chain.Genesis(), engine.config)
	header.Coinbase = rewardAddress
	require.NoError(t, engine.Prepare(chain, header))
	require.Equal(t, rewardAddress, header.Coinbase)
	require.Equal(t, emptyNonce, header.Nonce)
}

// An unsigned block of number 0 with the right state root became the head.
func TestInsertRefusesAnUnsignedBlockZero(t *testing.T) {
	chain, engine := newBlockChain(4)
	genesis := chain.Genesis()
	header := makeBlockWithoutSeal(chain, engine, genesis).Header()
	header.Number = new(big.Int)
	state, _, err := chain.StateAt(genesis.Root())
	require.NoError(t, err)
	_, err = engine.Finalize(chain, header, state, nil, nil, nil, nil)
	require.NoError(t, err)
	header.Root = state.IntermediateRoot(chain.Config().IsEIP158(header.Number))

	_, err = chain.InsertChain(types.Blocks{types.NewBlockWithHeader(header)})
	require.True(t, errors.Is(err, consensus.ErrInvalidNumber), "have %v", err)
	require.Equal(t, genesis.Hash(), chain.CurrentBlock().Hash())
	require.Equal(t, genesis.Hash(), chain.GetBlockByNumber(0).Hash())
}
