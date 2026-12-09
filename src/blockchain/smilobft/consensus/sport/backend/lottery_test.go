package backend

import (
	"context"
	"crypto/ecdsa"
	"go-smilo/src/blockchain/smilobft/triedb"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/consensus/sport/smilobftcore"
	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// newLotteryChain is a chain of n validators with the lottery speaker policy. The
// returned engine signs with the first key.
func newLotteryChain(t *testing.T, n int) (*core.BlockChain, *backend, []*ecdsa.PrivateKey) {
	genesis, keys := getGenesisAndKeys(n)
	db := rawdb.NewMemoryDatabase()
	config := *sport.DefaultConfig
	config.SpeakerPolicy = sport.Lottery
	config.BlockPeriod = 0 // a block from the future is only queued
	engine := New(&config, keys[0], db).(*backend)
	genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, genesis.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	require.NoError(t, engine.Start(context.Background(), chain, chain.CurrentFullBlock, chain.HasBadBlock))
	return chain, engine, keys
}

func sealedBlock(t *testing.T, chain *core.BlockChain, engine *backend, parent *types.Block) *types.Block {
	block := makeBlockWithoutSeal(chain, engine, parent)
	block, err := engine.updateBlock(parent.Header(), block)
	require.NoError(t, err)
	return block
}

// withProof replaces the lottery proof of a block and seals it again.
func withProof(t *testing.T, engine *backend, parent, block *types.Block, proof []byte) *types.Header {
	header := block.Header()
	extra, err := types.ExtractSportExtra(header)
	require.NoError(t, err)
	extra.LotteryProof, extra.Seal = proof, []byte{}
	payload, err := rlp.EncodeToBytes(&extra)
	require.NoError(t, err)
	header.Extra = append(header.Extra[:types.SportExtraVanity], payload...)
	sealed, err := engine.updateBlock(parent.Header(), block.WithSeal(header))
	require.NoError(t, err)
	return sealed.Header()
}

func TestLotteryHeaderVerification(t *testing.T) {
	chain, engine, keys := newLotteryChain(t, 4)
	genesis := chain.Genesis()
	block := sealedBlock(t, chain, engine, genesis)

	// the committed seals are checked last
	assert.Equal(t, errEmptyCommittedSeals, engine.VerifyHeader(chain, block.Header(), false))

	input, err := lotteryInput(genesis.Header(), 1)
	require.NoError(t, err)
	_, own, err := vrf.Prove(keys[0], input)
	require.NoError(t, err)
	_, other, err := vrf.Prove(keys[1], input)
	require.NoError(t, err)
	nextInput, err := lotteryInput(genesis.Header(), 2)
	require.NoError(t, err)
	_, wrongNumber, err := vrf.Prove(keys[0], nextInput)
	require.NoError(t, err)

	assert.Equal(t, errEmptyCommittedSeals, engine.VerifyHeader(chain, withProof(t, engine, genesis, block, own), false), "own proof")
	assert.Equal(t, errInvalidLotteryProof, engine.VerifyHeader(chain, withProof(t, engine, genesis, block, nil), false), "no proof")
	assert.Equal(t, errInvalidLotteryProof, engine.VerifyHeader(chain, withProof(t, engine, genesis, block, other), false), "proof of another node")
	assert.Equal(t, errInvalidLotteryProof, engine.VerifyHeader(chain, withProof(t, engine, genesis, block, wrongNumber), false), "proof for another number")
}

func TestRoundRobinRefusesLotteryProof(t *testing.T) {
	chain, engine := newBlockChain(1)
	block := sealedBlock(t, chain, engine, chain.Genesis())
	assert.Equal(t, errEmptyCommittedSeals, engine.VerifyHeader(chain, block.Header(), false))

	header := withProof(t, engine, chain.Genesis(), block, make([]byte, vrf.ProofLen))
	assert.Equal(t, errUnexpectedLotteryProof, engine.VerifyHeader(chain, header, false))
}

// commit adds the committed seals of all validators and inserts the block.
func commit(t *testing.T, chain *core.BlockChain, keys []*ecdsa.PrivateKey, block *types.Block) *types.Block {
	header := block.Header()
	var seals [][]byte
	for _, key := range keys {
		seal, err := crypto.Sign(crypto.Keccak256(smilobftcore.PrepareCommittedSeal(header.Hash())), key)
		require.NoError(t, err)
		seals = append(seals, seal)
	}
	require.NoError(t, writeCommittedSeals(header, seals))
	block = block.WithSeal(header)
	_, err := chain.InsertChain(types.Blocks{block})
	require.NoError(t, err)
	require.Equal(t, block.Hash(), chain.CurrentBlock().Hash(), "the block was not inserted")
	return block
}

func speakers(engine *backend, block *types.Block, rounds uint64) []common.Address {
	set := engine.Fullnodes(block).Copy()
	var out []common.Address
	for round := uint64(0); round < rounds; round++ {
		set.CalcSpeaker(common.Address{}, round)
		out = append(out, set.GetSpeaker().Address())
	}
	return out
}

// Every node has to draw the same speakers, and they must change with the
// randomness of each block.
func TestLotterySpeakers(t *testing.T) {
	chain, engine, keys := newLotteryChain(t, 4)
	// a second node on the same chain
	other := New(engine.config, keys[1], engine.db).(*backend)
	require.NoError(t, other.Start(context.Background(), chain, chain.CurrentFullBlock, chain.HasBadBlock))

	const rounds = 8
	parent := chain.Genesis()
	seeds := map[string]bool{}
	drawn := map[common.Address]bool{}
	for number := 0; number <= 5; number++ {
		seed, err := lotterySeed(parent.Header())
		require.NoError(t, err)
		assert.Len(t, seed, 32)
		assert.False(t, seeds[string(seed)], "the seed of block %d was seen before", number)
		seeds[string(seed)] = true

		mine := speakers(engine, parent, rounds)
		assert.Equal(t, mine, speakers(other, parent, rounds), "block %d", number)
		for _, speaker := range mine {
			drawn[speaker] = true
		}
		if number < 5 {
			parent = commit(t, chain, keys, sealedBlock(t, chain, engine, parent))
		}
	}
	assert.Len(t, drawn, 4, "every validator should have won a draw")

	// the shared snapshot must not carry the seed of one height into another
	assert.Equal(t, speakers(engine, chain.Genesis(), rounds), speakers(other, chain.Genesis(), rounds))
}

// A chain which ran round robin with "policy": 1 can't be switched to the lottery.
func TestLotteryRefusesRoundRobinChain(t *testing.T) {
	chain, engine, keys := newLotteryChain(t, 1)
	require.NoError(t, engine.Stop())

	// a block as made without the lottery
	block := sealedBlock(t, chain, engine, chain.Genesis())
	header := withProof(t, engine, chain.Genesis(), block, nil)
	roundRobin := *engine.config
	roundRobin.SpeakerPolicy = sport.RoundRobin
	engine.config = &roundRobin
	old := commit(t, chain, keys, block.WithSeal(header))

	lottery := *engine.config
	lottery.SpeakerPolicy = sport.Lottery
	engine.config = &lottery
	head := func() *types.Block { return old }
	assert.Equal(t, errNoLotteryOnChain, engine.Start(context.Background(), chain, head, chain.HasBadBlock))
}
