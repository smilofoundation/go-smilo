package monadbft

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// voteNet is a real chain of a node which is not a validator, fed with blocks which the test makes for a MonadBFT chain whose validators
// change by votes: every header is checked by the rules of the engine (verifyHeader), the QC against the window of its block, the leader
// from the window after the parent with the QC the block carries.
type voteNet struct {
	t       testing.TB
	cfg     *params.ChainConfig
	keys    map[common.Address]*ecdsa.PrivateKey
	vals    []common.Address // the genesis validators
	joiner  common.Address
	genesis *types.Block
	b       *Backend
	chain   *core.BlockChain
	gen     func(parent *types.Block, header func(*types.Header)) *types.Block
	secrets map[common.Address]blst.SecretKey // the BLS keys, for a chain with bls-keys
	// leaderFn, when set, is the leader of the view after the parent (a model of the leader reputation)
	leaderFn func(parent *types.Block, qcView, view uint64) common.Address
}

func newVoteNet(t testing.TB, voting bool) *voteNet { return newVoteNetOpts(t, voting, false) }

// newVoteNetOpts is newVoteNet for a chain with the BLS keys of the four validators in its genesis, and the key of the fifth to be put in a vote.
func newVoteNetOpts(t testing.TB, voting, bls bool) *voteNet {
	return newVoteNetWith(t, voting, bls, nil)
}

// newVoteNetWith is newVoteNetOpts with a change of the config before the chain is made.
func newVoteNetWith(t testing.TB, voting, bls bool, mutate func(*params.MonadBFTConfig)) *voteNet {
	n := &voteNet{t: t, keys: map[common.Address]*ecdsa.PrivateKey{}, secrets: map[common.Address]blst.SecretKey{}}
	for i := 0; i < 5; i++ {
		key, _ := crypto.GenerateKey()
		a := crypto.PubkeyToAddress(key.PublicKey)
		n.keys[a] = key
		if i < 4 {
			n.vals = append(n.vals, a)
		} else {
			n.joiner = a
		}
	}
	mc := &params.MonadBFTConfig{Validators: n.vals, RoundTimeout: 500}
	if voting {
		mc.ValidatorVoteBlock, mc.Epoch = big.NewInt(1), 8
	}
	if bls {
		mc.BLSKeys = map[common.Address]params.BLSKey{}
		for a := range n.keys {
			secret, err := blst.RandKey()
			require.NoError(t, err)
			n.secrets[a] = secret
			if a != n.joiner {
				key, proof := blscert.Prove(big.NewInt(1337), a, secret)
				mc.BLSKeys[a] = params.BLSKey{Key: key, Proof: proof}
			}
		}
	}
	if mutate != nil {
		mutate(mc)
	}
	n.cfg = &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, MonadBFT: mc}
	gspec := core.Genesis{Config: n.cfg, GasLimit: 30_000_000, Difficulty: big.NewInt(1), Mixhash: types.MonadDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db, db2 := rawdb.NewMemoryDatabase(), rawdb.NewMemoryDatabase()
	n.genesis = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	other, _ := crypto.GenerateKey() // a node which is not a validator
	var opts []Option
	if bls {
		observer, err := blst.RandKey() // not the key of any validator
		require.NoError(t, err)
		opts = append(opts, WithBLS(big.NewInt(1337), observer))
	}
	b, err := New(mc, other, db, "", opts...)
	require.NoError(t, err)
	b.period = 0
	n.b = b
	n.chain, err = core.NewBlockChain(db, nil, n.cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	b.chain = n.chain
	t.Cleanup(n.chain.Stop)
	n.gen = func(parent *types.Block, header func(*types.Header)) *types.Block {
		blocks, _ := core.GenerateChain(n.cfg, parent, b, db2, 1, func(_ int, g *core.BlockGen) {})
		h := blocks[0].Header()
		h.MixDigest, h.Extra, h.Difficulty = types.MonadDigest, make([]byte, types.BFTExtraVanity), big.NewInt(1)
		header(h)
		return blocks[0].WithSeal(h)
	}
	return n
}

// stateOf is the validators after the block (the genesis state for the genesis).
func (n *voteNet) stateOf(blk *types.Block) *jvals.State {
	if blk.NumberU64() == 0 {
		return n.b.sets.Genesis()
	}
	st, err := n.b.stateOf(blk.Hash())
	require.NoError(n.t, err)
	return st
}

// certsOf is the certifier of the window of the block as validator a has it, with its BLS key.
func (n *voteNet) certsOf(a common.Address, parent *types.Block) *monadcert.Certifier {
	lists := n.stateOf(parent).Window()
	plain := make([][]common.Address, len(lists))
	keys := map[common.Address][]byte{}
	for i, l := range lists {
		plain[i] = l.Addrs
		for j, k := range l.Keys {
			keys[l.Addrs[j]] = k
		}
	}
	c, err := monadcert.NewWindow(plain, func(x common.Address) []byte { return keys[x] }, n.genesis.Hash(), big.NewInt(1337), a, n.secrets[a])
	require.NoError(n.t, err)
	return c
}

// qc is the QC of the block of the view: signed by every validator of the window of the block (all of them have a key here).
func (n *voteNet) qc(parent *types.Block, view uint64) *types.MonadQC {
	if n.b.sets == nil {
		return n.qcBy(parent, view, n.vals)
	}
	return n.qcBy(parent, view, jvals.Union(n.stateOf(parent).Window()))
}

// qcBy is the QC of the block of the view signed by the validators named.
func (n *voteNet) qcBy(parent *types.Block, view uint64, window []common.Address) *types.MonadQC {
	qc := &types.MonadQC{View: view, BlockHash: parent.Hash()}
	if parent.NumberU64() == 0 {
		return qc
	}
	if len(n.secrets) > 0 {
		set := map[common.Address][]byte{}
		for _, a := range window {
			set[a] = n.certsOf(a, parent).SignVote(view, parent.Hash())
		}
		out, err := n.certsOf(window[0], parent).BuildQC(view, parent.Hash(), set)
		require.NoError(n.t, err)
		return out
	}
	for _, a := range window {
		sig, err := crypto.Sign(types.MonadVoteHash(view, parent.Hash()).Bytes(), n.keys[a])
		require.NoError(n.t, err)
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

// leader is the leader of the view of a block on the parent with the QC of qcView: from the list in effect after that parent.
func (n *voteNet) leader(parent *types.Block, qcView, view uint64) common.Address {
	if n.leaderFn != nil {
		return n.leaderFn(parent, qcView, view)
	}
	if n.b.sets == nil {
		return n.vals[view%uint64(len(n.vals))]
	}
	eff := n.b.sets.Preview(n.stateOf(parent), qcView).Eff
	return eff.Addrs[view%uint64(len(eff.Addrs))]
}

// block makes the block of the view on the parent (whose own view is parentView, the view of the QC it carries), signed by its leader.
// vote, when it is not nil, is the vote the header carries (when it is allowed: not at a checkpoint); mutate changes the extra before it
// is signed.
func (n *voteNet) block(parent *types.Block, parentView, view uint64, vote *types.ValidatorVote, mutate func(*types.MonadExtra)) *types.Block {
	leader := n.leader(parent, parentView, view)
	return n.gen(parent, func(h *types.Header) {
		h.Coinbase = leader
		extra := &types.MonadExtra{BlockView: view, QC: n.qc(parent, parentView)}
		if n.b.sets != nil {
			extra.Vote, extra.Key, extra.Proof, extra.Checkpoint = n.b.sets.Prepare(n.stateOf(parent), parentView, leader)
		}
		if vote != nil && extra.Checkpoint == nil {
			extra.Vote, extra.Key, extra.Proof = vote, nil, nil
			if len(n.secrets) > 0 && vote.VoteType == types.QBFTAuthVote {
				extra.Key, extra.Proof = blscert.Prove(big.NewInt(1337), vote.RecipientAddress, n.secrets[vote.RecipientAddress])
			}
		}
		if mutate != nil {
			mutate(extra)
		}
		require.NoError(n.t, types.SetMonadExtra(h, extra))
		hash, err := types.MonadSealHash(h)
		require.NoError(n.t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[leader])
		require.NoError(n.t, err)
		require.NoError(n.t, types.SetMonadExtra(h, extra))
	})
}

func (n *voteNet) insert(blocks ...*types.Block) error {
	_, err := n.chain.InsertChain(blocks)
	return err
}

func addVote(a common.Address) *types.ValidatorVote {
	return &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTAuthVote}
}

// growListWith appends the byte (an empty string, 0x80, or an empty list, 0xc0) to the payload of the RLP list in enc: the same fields in
// another encoding.
func growListWith(enc []byte, tail byte) []byte {
	if len(enc) == 0 || enc[0] < 0xc0 {
		return enc
	}
	if enc[0] <= 0xf7 {
		if int(enc[0]-0xc0)+1 > 55 {
			return enc
		}
		return append(append([]byte{enc[0] + 1}, enc[1:]...), tail)
	}
	// a long list: the length is in the next bytes, which grows by one (no carry in the cases of these tests: a length below 255)
	n := int(enc[0] - 0xf7)
	length := 0
	for _, c := range enc[1 : 1+n] {
		length = length<<8 | int(c)
	}
	length++
	out := []byte{enc[0]}
	for i := n - 1; i >= 0; i-- {
		out = append(out, byte(length>>(8*uint(i))))
	}
	return append(append(out, enc[1+n:]...), tail)
}

// A fifth validator is voted in by three of the four, the list changes at the checkpoint, and the blocks are checked by the rules of the
// engine all along: the QC against the window of its block (the four, then the four and the five at the same time), the leader from the
// list in effect. The same with the BLS keys of the validators in the genesis.
func TestVotesAddAValidatorOnARealChain(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		n := newVoteNetOpts(t, true, bls)
		parent, view := n.genesis, uint64(0)
		next := func(vote *types.ValidatorVote) *types.Block {
			b := n.block(parent, view, view+1, vote, nil)
			require.NoError(t, n.insert(b), "block %d", b.NumberU64())
			parent, view = b, view+1
			return b
		}
		next(nil)
		// every leader votes in its block (the votes are the leaders', one each): three of the four pass it, before the checkpoint at 8
		for i := 0; i < 6 && n.stateOf(parent).Delta == nil; i++ {
			next(addVote(n.joiner))
		}
		require.NotNil(t, n.stateOf(parent).Delta, "three of four pass the vote")
		require.Less(t, parent.NumberU64(), uint64(8))
		joined := false
		for i := 0; i < 40 && !joined; i++ {
			next(nil)
			joined = n.stateOf(parent).Latest().Has(n.joiner)
		}
		require.True(t, joined, "the list of a checkpoint has the new validator")
		// both lists count until the checkpoint is committed: three of the four old validators are a quorum of the old list (3 of 4) and not of
		// the new one (4 of 5), and four of the old are a quorum of both
		require.Len(t, n.stateOf(parent).Window(), 2, "the new list is pending")
		three := n.block(parent, view, view+1, nil, func(e *types.MonadExtra) { e.QC = n.qcBy(parent, view, n.vals[:3]) })
		require.Error(t, n.insert(three), "three of the four old validators are no quorum of the window")
		four := n.block(parent, view, view+1, nil, func(e *types.MonadExtra) { e.QC = n.qcBy(parent, view, n.vals) })
		require.NoError(t, n.insert(four), "the four old validators are four of the five too")
		parent, view = four, view+1
		// the new validator leads views too, and certifies: blocks keep being accepted
		led := false
		for i := 0; i < 20; i++ {
			if next(nil).Coinbase() == n.joiner {
				led = true
			}
		}
		require.True(t, led, "the validator which joined proposed a block, accepted by the rules of the others")

		// a node which starts cold (no cache, as after a restart) computes the same windows for every block of the chain
		other, _ := crypto.GenerateKey()
		var opts []Option
		if bls {
			observer, err := blst.RandKey()
			require.NoError(t, err)
			opts = append(opts, WithBLS(big.NewInt(1337), observer))
		}
		cold, err := New(n.b.config, other, n.b.db, "", opts...)
		require.NoError(t, err)
		cold.chain = n.chain
		count := 0
		for h := parent.Header(); h != nil && h.Number.Sign() > 0; h = n.chain.GetHeaderByHash(h.ParentHash) {
			warm, err := n.b.stateOf(h.Hash())
			require.NoError(t, err)
			fresh, err := cold.stateOf(h.Hash())
			require.NoError(t, err)
			require.Equal(t, warm.Window(), fresh.Window(), "the lists after block %d", h.Number)
			require.Equal(t, warm.Rounds, fresh.Rounds, "block %d", h.Number)
			count++
		}
		require.Greater(t, count, 8)
	})
}

// A chain whose validators are fixed has none of the fields of the votes.
func TestVotesFieldsRefusedWithoutVoting(t *testing.T) {
	n := newVoteNet(t, false)
	b := n.block(n.genesis, 0, 1, nil, func(e *types.MonadExtra) { e.Vote = addVote(n.joiner) })
	require.Error(t, n.insert(b))
	b = n.block(n.genesis, 0, 1, nil, func(e *types.MonadExtra) { e.Key = []byte{1} })
	require.Error(t, n.insert(b))
	require.NoError(t, n.insert(n.block(n.genesis, 0, 1, nil, nil)))

	// an empty vote and an empty key are the same extra as none in another encoding: refused (a node of the release before refuses them)
	b = n.block(n.genesis, 0, 1, nil, func(e *types.MonadExtra) { e.Key = []byte{} })
	require.Error(t, n.insert(b), "an empty key which is not nil, on a chain without votes")
	b = n.block(n.genesis, 0, 1, nil, func(e *types.MonadExtra) { e.Proof = []byte{} })
	require.Error(t, n.insert(b), "an empty proof which is not nil, on a chain without votes")

	// a second encoding of the same extra is another hash for one signature: the votes for the block would split
	b = n.block(n.genesis, 0, 1, nil, nil)
	h := b.Header()
	h.Extra = append(append([]byte{}, h.Extra[:types.BFTExtraVanity]...), growListWith(h.Extra[types.BFTExtraVanity:], 0xc0)...)
	require.Error(t, n.insert(b.WithSeal(h)), "a trailing empty vote on a chain without votes")
}

// A header of a chain with votes is refused when its extra data is a second encoding of the same fields, or when it carries a vote at a
// checkpoint, a vote which is not well formed, a checkpoint which is not the list the rules give or none at all.
func TestVotesHeaderRules(t *testing.T) {
	n := newVoteNet(t, true)
	// the encoding with a trailing empty field
	b := n.block(n.genesis, 0, 1, nil, nil)
	h := b.Header()
	enc := append([]byte{}, h.Extra[types.BFTExtraVanity:]...)
	h.Extra = append(append([]byte{}, h.Extra[:types.BFTExtraVanity]...), growListWith(enc, 0x80)...)
	require.Error(t, n.insert(b.WithSeal(h)), "a second encoding of the same extra is another header for a signature")
	h2 := b.Header()
	h2.Extra = append(append([]byte{}, h2.Extra[:types.BFTExtraVanity]...), growListWith(enc, 0xc0)...)
	require.Error(t, n.insert(b.WithSeal(h2)), "a trailing empty vote")

	// an empty key which is not nil, without a vote: one more encoding of "no vote"
	require.Error(t, n.insert(n.block(n.genesis, 0, 1, nil, func(e *types.MonadExtra) { e.Key = []byte{} })), "a key without a vote")

	// a vote which changes nothing (an Auth for a member) is no fault of the header, as in QBFT: the tally ignores it
	idle := n.block(n.genesis, 0, 1, addVote(n.vals[1]), nil)
	require.NoError(t, n.insert(idle))
	require.Nil(t, n.stateOf(idle).Delta)
	require.Equal(t, n.vals, n.stateOf(idle).Latest().Addrs)
	// a vote with a type which is none, and one for the zero address
	for _, v := range []*types.ValidatorVote{{RecipientAddress: n.joiner, VoteType: 7}, {VoteType: types.QBFTAuthVote}} {
		require.Error(t, n.insert(n.block(n.genesis, 0, 1, v, nil)), "a vote which is not well formed")
	}

	// a QC of the parent which has fewer signatures than a quorum of the window
	short := n.block(idle, 1, 2, nil, func(e *types.MonadExtra) { e.QC.Sigs = e.QC.Sigs[:1] })
	require.Error(t, n.insert(short), "a QC without a quorum")

	// a good chain to the first checkpoint, then a vote at it
	parent, view := idle, uint64(1)
	for i := 0; i < 6; i++ {
		blk := n.block(parent, view, view+1, nil, nil)
		require.NoError(t, n.insert(blk))
		parent, view = blk, view+1
	}
	cp := n.block(parent, view, view+1, nil, func(e *types.MonadExtra) {
		require.NotNil(t, e.Checkpoint, "block 8 is a checkpoint")
		e.Checkpoint = nil
	})
	require.Error(t, n.insert(cp), "a checkpoint header without its checkpoint")
	cp = n.block(parent, view, view+1, nil, func(e *types.MonadExtra) { e.Vote = addVote(n.joiner) })
	require.Error(t, n.insert(cp), "a vote at a checkpoint")
	cp = n.block(parent, view, view+1, nil, func(e *types.MonadExtra) { e.Checkpoint.Validators = append(e.Checkpoint.Validators, n.joiner) })
	require.Error(t, n.insert(cp), "a checkpoint which is not the list the rules give")
	require.NoError(t, n.insert(n.block(parent, view, view+1, nil, nil)))
}

// A header with a leader which is not the one of the window after its parent with the QC it carries, and one with a coinbase which is
// not its proposer, are refused on a chain with votes; a header which is the same with the leader of the list after a change is taken.
func TestVotesLeaderOfTheHeader(t *testing.T) {
	n := newVoteNet(t, true)
	wrong := n.vals[3] // the view 1 is led by the validator 1
	b := n.gen(n.genesis, func(h *types.Header) {
		h.Coinbase = wrong
		extra := &types.MonadExtra{BlockView: 1, QC: n.qc(n.genesis, 0)}
		require.NoError(t, types.SetMonadExtra(h, extra))
		hash, err := types.MonadSealHash(h)
		require.NoError(t, err)
		extra.Seal, _ = crypto.Sign(hash.Bytes(), n.keys[wrong])
		require.NoError(t, types.SetMonadExtra(h, extra))
	})
	assert.Error(t, n.insert(b), "a block of the view 1 by a validator which does not lead it")
	// the right coinbase, signed by another key
	forged := n.gen(n.genesis, func(h *types.Header) {
		h.Coinbase = n.vals[1]
		extra := &types.MonadExtra{BlockView: 1, QC: n.qc(n.genesis, 0)}
		require.NoError(t, types.SetMonadExtra(h, extra))
		hash, err := types.MonadSealHash(h)
		require.NoError(t, err)
		extra.Seal, _ = crypto.Sign(hash.Bytes(), n.keys[n.vals[2]])
		require.NoError(t, types.SetMonadExtra(h, extra))
	})
	assert.Error(t, n.insert(forged), "a block of the leader signed by another validator")
	assert.NoError(t, n.insert(n.block(n.genesis, 0, 1, nil, nil)))
}

// follower is a second node on the same genesis with an empty chain: it takes the blocks of this one in whatever batches.
func (n *voteNet) follower() *voteNet {
	f := &voteNet{t: n.t, cfg: n.cfg, keys: n.keys, vals: n.vals, joiner: n.joiner, secrets: n.secrets}
	gspec := core.Genesis{Config: n.cfg, GasLimit: 30_000_000, Difficulty: big.NewInt(1), Mixhash: types.MonadDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db := rawdb.NewMemoryDatabase()
	f.genesis = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	require.Equal(n.t, n.genesis.Hash(), f.genesis.Hash())
	other, _ := crypto.GenerateKey()
	var opts []Option
	if len(n.secrets) > 0 {
		observer, err := blst.RandKey()
		require.NoError(n.t, err)
		opts = append(opts, WithBLS(big.NewInt(1337), observer))
	}
	b, err := New(n.b.config, other, db, "", opts...)
	require.NoError(n.t, err)
	b.period = 0
	f.b = b
	f.chain, err = core.NewBlockChain(db, nil, n.cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(n.t, err)
	b.chain = f.chain
	n.t.Cleanup(f.chain.Stop)
	return f
}

// A node which syncs gets batches of any cut: the headers are checked against the windows of the blocks of the batch which are not in its
// chain yet, as they are one at a time. The chain has the vote, the checkpoint (block 8), the pending list and the new validator leading.
func TestVotesChainInABatch(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		n := newVoteNetOpts(t, true, bls)
		parent, view := n.genesis, uint64(0)
		var blocks []*types.Block
		for i := 0; i < 30; i++ {
			var vote *types.ValidatorVote
			if i < 6 {
				vote = addVote(n.joiner)
			}
			b := n.block(parent, view, view+1, vote, nil)
			require.NoError(t, n.insert(b))
			blocks = append(blocks, b)
			parent, view = b, view+1
		}
		require.True(t, n.stateOf(parent).Latest().Has(n.joiner), "the chain has the new validator")

		require.NoError(t, n.follower().insert(blocks...), "the whole chain in one batch")
		for _, cut := range []int{1, 7, 8, 9, 15} {
			f := n.follower()
			require.NoError(t, f.insert(blocks[:cut]...))
			require.NoError(t, f.insert(blocks[cut:]...), "a batch which starts at %d, the windows of the chain before it and of its own headers", cut)
		}
		// a batch whose first block has no parent here is an unknown ancestor and no verdict
		require.Error(t, n.follower().insert(blocks[9:]...))
		// and a header in the middle of a batch which is wrong stops it there
		bad := append([]*types.Block{}, blocks[:12]...)
		bad[10] = n.block(blocks[9], 10, 11, nil, func(e *types.MonadExtra) { e.QC = n.qcBy(blocks[9], 10, n.vals[:1]) })
		g := n.follower()
		require.Error(t, g.insert(bad...))
		require.Less(t, g.chain.CurrentBlock().Number.Uint64(), uint64(11), "the wrong block and what follows it are not in")
	})
}
