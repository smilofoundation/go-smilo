package backend

import (
	"errors"
	"go-smilo/src/blockchain/smilobft/core"
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// joiner adds a key which is not in the genesis, and gives its id.
func (c *chain) joiner() int {
	key, _ := crypto.GenerateKey()
	c.keys = append(c.keys, key)
	c.addrs = append(c.addrs, crypto.PubkeyToAddress(key.PublicKey))
	secret, _ := blst.RandKey()
	c.secrets = append(c.secrets, secret)
	return len(c.keys) - 1
}

// by makes the next block as the validator id would.
func (c *chain) by(t *testing.T, parent *types.Block, id int) *types.Block {
	t.Helper()
	address := c.engine.address
	c.engine.address = c.addrs[id]
	defer func() { c.engine.address = address }()
	return c.next(t, parent)
}

// add makes the block of the validator id, seals it with the validators sealers and puts it on the chain.
func (c *chain) add(t *testing.T, id int, sealers ...int) *types.Block {
	t.Helper()
	parent := c.chain.GetBlockByHash(c.chain.CurrentBlock().Hash())
	block := c.by(t, parent, id)
	blk := sealed(t, block, c.seals(block, 0, sealers...), 0)
	if _, err := c.chain.InsertChain(types.Blocks{blk}); err != nil {
		t.Fatalf("block %d: %v", blk.NumberU64(), err)
	}
	if c.chain.CurrentBlock().Hash() != blk.Hash() {
		t.Fatalf("block %d is not the head", blk.NumberU64())
	}
	return blk
}

func voting(block int64) func(*params.HotStuffConfig) {
	return func(cfg *params.HotStuffConfig) { cfg.ValidatorVoteBlock = big.NewInt(block) }
}

func extraOf(t *testing.T, b *types.Block) *types.QBFTExtra {
	t.Helper()
	extra, err := types.ExtractQBFTExtra(b.Header())
	if err != nil {
		t.Fatal(err)
	}
	return extra
}

// Three of four validators vote a fifth in: from the next block the quorum is four of five, then they vote it out again. A
// second chain takes the same blocks in one batch.
func TestValidatorsChangeByVote(t *testing.T) {
	c := newChainWith(t, 4, voting(2))
	fifth := c.joiner()
	api := &API{chain: consensus.ToChainReader(c.chain), hotstuff: c.engine}
	if err := api.Propose(c.addrs[fifth], true, nil, nil); err != nil {
		t.Fatal(err)
	}
	all := []int{0, 1, 2}

	var blocks types.Blocks
	blocks = append(blocks, c.add(t, 0, all...)) // block 1, before the votes: nothing is in it
	if extraOf(t, blocks[0]).Vote != nil {
		t.Fatal("a vote before the block of the votes")
	}
	for i, proposer := range []int{0, 1, 2} {
		blk := c.add(t, proposer, all...)
		blocks = append(blocks, blk)
		extra := extraOf(t, blk)
		if extra.Vote == nil || extra.Vote.RecipientAddress != c.addrs[fifth] || extra.Vote.VoteType != types.QBFTAuthVote {
			t.Fatalf("block %d: vote %+v", blk.NumberU64(), extra.Vote)
		}
		if want := 4 + i/2; len(extra.Validators) != want {
			t.Fatalf("block %d names %d validators, want %d", blk.NumberU64(), len(extra.Validators), want)
		}
		if i == 1 {
			state, err := api.GetVotes(nil)
			if err != nil || len(state.Votes) != 2 {
				t.Fatalf("open votes: %v %+v", err, state)
			}
		}
	}

	// block 5 is of five validators: three seals are not a quorum, four are
	parent := blocks[len(blocks)-1]
	block := c.by(t, parent, fifth)
	if err := c.verify(sealed(t, block, c.seals(block, 0, all...), 0)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Fatalf("three seals of five validators: %v", err)
	}
	blocks = append(blocks, c.add(t, fifth, 0, 1, 2, fifth))
	rpcNumber := rpc.BlockNumber(5)
	validators, err := api.GetValidators(&rpcNumber)
	if err != nil || len(validators) != 5 {
		t.Fatalf("validators of block 5: %v %v", validators, err)
	}

	// and out again: three of five
	api.Discard(c.addrs[fifth])
	if err := api.Propose(c.addrs[fifth], false, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, proposer := range []int{0, 1, 2} {
		blocks = append(blocks, c.add(t, proposer, 0, 1, 2, fifth))
	}
	if got := extraOf(t, blocks[len(blocks)-1]).Validators; !slices.Equal(got, c.addrs[:4]) {
		t.Fatalf("validators after the drop: %v", got)
	}
	blocks = append(blocks, c.add(t, 3, all...))
	block = c.by(t, blocks[len(blocks)-1], fifth)
	if err := c.verify(sealed(t, block, c.seals(block, 0, all...), 0)); err == nil {
		t.Fatal("a block of a validator which was dropped")
	}

	// a node which syncs verifies them as one batch, before any of them is in its chain
	other := c.copy(t)
	headers := make([]*types.Header, len(blocks))
	for i, b := range blocks {
		headers[i] = b.Header()
	}
	abort, results := other.engine.VerifyHeaders(other.chain, headers, make([]bool, len(headers)))
	defer close(abort)
	for i := range headers {
		if err := <-results; err != nil {
			t.Fatalf("header %d of the batch: %v", i+1, err)
		}
	}
	if _, err := other.chain.InsertChain(blocks); err != nil {
		t.Fatal(err)
	}
}

// Without the block of the votes, or before it, a header with a vote is refused.
func TestVoteWithoutItsFork(t *testing.T) {
	for name, setup := range map[string]func(*params.HotStuffConfig){"never": func(*params.HotStuffConfig) {}, "later": voting(10)} {
		c := newChainWith(t, 4, setup)
		block := c.next(t, c.chain.Genesis())
		h := block.Header()
		extra := extraOf(t, block)
		extra.Vote = &types.ValidatorVote{RecipientAddress: common.Address{1}, VoteType: types.QBFTAuthVote}
		if err := types.SetQBFTExtra(h, extra); err != nil {
			t.Fatal(err)
		}
		withVote := block.WithSeal(h)
		if err := c.verify(sealed(t, withVote, c.seals(withVote, 0, 0, 1, 2), 0)); !errors.Is(err, errVoteNotSupported) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// From the block of the votes on, a sealed block stays: a longer chain from below the head is not taken. Without it the
// longer chain wins, as before.
func TestSealedBlockIsNotReorged(t *testing.T) {
	for name, from := range map[string]int64{"with votes": 1, "without": -1, "votes later": 10} {
		keeps := from == 1
		setup := func(*params.HotStuffConfig) {}
		if from >= 0 {
			setup = voting(from)
		}
		c := newChainWith(t, 4, setup)
		first := c.add(t, 0, 0, 1, 2)
		second := c.add(t, 1, 0, 1, 2)

		// another chain from the first block, one longer
		var side types.Blocks
		parent := first
		for i := 0; i < 2; i++ {
			block := c.by(t, parent, 3)
			blk := sealed(t, block, c.seals(block, 0, 1, 2, 3), 0)
			side = append(side, blk)
			// the block which makes the other chain the longer one is refused with an error where the sealed block stays
			var want error
			if keeps && i == 1 {
				want = core.ErrDropsSealedBlock
			}
			if _, err := c.chain.InsertChain(types.Blocks{blk}); !errors.Is(err, want) {
				t.Fatalf("%s: side block %d: %v", name, i, err)
			}
			parent = blk
		}
		head := c.chain.CurrentBlock().Hash()
		if keeps && head != second.Hash() {
			t.Fatalf("%s: the sealed head was dropped", name)
		}
		if !keeps && head != side[1].Hash() {
			t.Fatalf("%s: the longer chain was not taken: %d", name, c.chain.CurrentBlock().Number)
		}
	}
}
