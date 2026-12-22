package chainedhotstuff

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A node which is not a validator makes a block its head only when the header of a child holds the certificate of it (#302).
type followerNet struct {
	t       *testing.T
	cfg     *params.ChainConfig
	keys    []*ecdsa.PrivateKey
	vals    []common.Address
	genesis *types.Block
	builder *Backend
	chain   *core.BlockChain // the node which is not a validator
	gen     func(parent *types.Block, header func(*types.Header)) *types.Block
}

func newFollowerNet(t *testing.T) *followerNet {
	n := &followerNet{t: t}
	for i := 0; i < 4; i++ {
		key, _ := crypto.GenerateKey()
		n.keys = append(n.keys, key)
		n.vals = append(n.vals, crypto.PubkeyToAddress(key.PublicKey))
	}
	n.cfg = &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, ChainedHotStuff: &params.ChainedHotStuffConfig{Validators: n.vals, RoundTimeout: 500}}
	gspec := core.Genesis{Config: n.cfg, GasLimit: 30_000_000, Difficulty: big.NewInt(1), Mixhash: types.ChainedHotStuffDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db, db2 := rawdb.NewMemoryDatabase(), rawdb.NewMemoryDatabase()
	n.genesis = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	other, _ := crypto.GenerateKey() // a node which is not a validator
	b, err := New(n.cfg.ChainedHotStuff, other, db, "")
	require.NoError(t, err)
	b.period = 0
	n.builder = b
	n.chain, err = core.NewBlockChain(db, nil, n.cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(n.chain.Stop)
	n.gen = func(parent *types.Block, header func(*types.Header)) *types.Block {
		blocks, _ := core.GenerateChain(n.cfg, parent, b, db2, 1, func(_ int, g *core.BlockGen) {})
		h := blocks[0].Header()
		h.MixDigest, h.Extra, h.Difficulty = types.ChainedHotStuffDigest, make([]byte, types.BFTExtraVanity), big.NewInt(1)
		header(h)
		return blocks[0].WithSeal(h)
	}
	return n
}

// block makes the block of the round on the parent, signed by the leader of the round, with the QC of the parent signed by the
// validators of the list. vanity makes two blocks of one leader and one round differ.
func (n *followerNet) block(parent *types.Block, parentRound, round uint64, vanity byte) *types.Block {
	leader := indexOf(n.vals, types.ChainedHotStuffLeader(n.vals, round))
	return n.gen(parent, func(h *types.Header) {
		h.Coinbase = n.vals[leader]
		h.Extra[0] = vanity
		qc := &types.JolteonQC{Round: parentRound, Hash: parent.Hash()}
		if parent.NumberU64() > 0 {
			vote := types.JolteonVoteHash(parentRound, parent.Hash())
			for i := 0; i < types.JolteonQuorum(len(n.keys)); i++ {
				sig, err := crypto.Sign(vote.Bytes(), n.keys[i])
				require.NoError(n.t, err)
				qc.Sigs = append(qc.Sigs, sig)
			}
		}
		extra := &types.JolteonExtra{Round: round, QC: qc}
		require.NoError(n.t, types.SetJolteonExtra(h, extra))
		hash, err := types.JolteonSealHash(h)
		require.NoError(n.t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[leader])
		require.NoError(n.t, err)
		require.NoError(n.t, types.SetJolteonExtra(h, extra))
	})
}

// chainOf makes the blocks 1..k of rounds 1..k (no timeouts).
func (n *followerNet) chainOf(k int, vanity byte) []*types.Block {
	var blocks []*types.Block
	parent := n.genesis
	for i := 1; i <= k; i++ {
		parent = n.block(parent, uint64(i-1), uint64(i), vanity)
		blocks = append(blocks, parent)
	}
	return blocks
}

func (n *followerNet) head() common.Hash { return n.chain.CurrentBlock().Hash() }

func (n *followerNet) insert(blocks ...*types.Block) {
	_, err := n.chain.InsertChain(blocks)
	require.NoError(n.t, err)
}

// The block of the leader has no certificate: the QC of it is in its child. The node does not make it its head.
func TestFollowerTakesNoBlockWithoutACertificate(t *testing.T) {
	n := newFollowerNet(t)
	blocks := n.chainOf(1, 0)
	n.insert(blocks[0])
	require.NotNil(t, n.chain.GetBlock(blocks[0].Hash(), 1), "the block is stored")
	require.Equal(t, n.genesis.Hash(), n.head(), "the head is the genesis: the block of the leader alone is not the head")
}

// The header of the child holds the QC of its parent: with it the parent is the head, and the child is the block without a certificate.
func TestFollowerHeadIsTheParentOfTheNewestBlock(t *testing.T) {
	n := newFollowerNet(t)
	blocks := n.chainOf(6, 0)
	n.insert(blocks[0], blocks[1])
	require.Equal(t, blocks[0].Hash(), n.head())
	// in one batch, and one by one
	n.insert(blocks[2], blocks[3], blocks[4])
	require.Equal(t, blocks[3].Hash(), n.head())
	n.insert(blocks[5])
	require.Equal(t, blocks[4].Hash(), n.head())
	// a block which is known: nothing moves
	n.insert(blocks[5])
	require.Equal(t, blocks[4].Hash(), n.head())
	n.insert(blocks[2])
	require.Equal(t, blocks[4].Hash(), n.head(), "a block which is known and is below the head does not move it")
}

// A faulty leader shows the node a block which the validators do not certify. The node does not take it, and the chain of the
// validators, which comes after it, is the head of the node.
func TestFollowerReturnsToTheCertifiedChain(t *testing.T) {
	n := newFollowerNet(t)
	faulty := n.chainOf(1, 7)[0] // round 1, signed by its leader only
	honest := n.chainOf(4, 0)    // round 1 by the same leader, with a child certifying it
	require.NotEqual(t, faulty.Hash(), honest[0].Hash())
	n.insert(faulty)
	require.Equal(t, n.genesis.Hash(), n.head())
	n.insert(honest[0], honest[1], honest[2])
	require.Equal(t, honest[1].Hash(), n.head(), "the head is a block of the certified chain")
	require.NotNil(t, n.chain.GetBlock(faulty.Hash(), 1), "the block of the faulty leader stays as a side block")
	require.Equal(t, honest[0].Hash(), n.chain.GetCanonicalHash(1))
}

func indexOf(set []common.Address, a common.Address) int {
	for i, v := range set {
		if v == a {
			return i
		}
	}
	return -1
}

// A node which is a validator keeps its head with its own engine: it does not answer that its blocks are certified by the child
// (consensus.CertifiedByChild), and a node which is not in the list of the validators does.
func TestFollowerMarkerIsFalseForAValidator(t *testing.T) {
	n := newFollowerNet(t)
	require.True(t, n.builder.CertifiedByChild(), "a node which is not a validator")
	for i, key := range n.keys {
		b, err := New(n.cfg.ChainedHotStuff, key, rawdb.NewMemoryDatabase(), "")
		require.NoError(t, err)
		require.False(t, b.CertifiedByChild(), "validator %d", i)
	}
}
