package fasthotstuff

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// voteNet is a real chain of a node which is not a validator, fed with blocks which the test makes for a chain whose validators
// change by votes: every header is checked by the rules of the engine (verifyHeader), the QCs against the window of the parent.
type voteNet struct {
	t       *testing.T
	cfg     *params.ChainConfig
	keys    map[common.Address]*ecdsa.PrivateKey
	vals    []common.Address // the genesis validators
	joiner  common.Address
	genesis *types.Block
	b       *Backend
	chain   *core.BlockChain
	gen     func(parent *types.Block, header func(*types.Header)) *types.Block
	secrets map[common.Address]blst.SecretKey // the BLS keys, for a chain with bls-keys
	// leaderFn, when set, is the leader of the round after the parent (a model of the leader reputation)
	leaderFn func(parent *types.Block, round uint64) common.Address
}

func newVoteNet(t *testing.T, voting bool) *voteNet { return newVoteNetOpts(t, voting, false) }

// newVoteNetOpts is newVoteNet for a chain with the BLS keys of the four validators in its genesis, and the key of the fifth to be put in a vote.
func newVoteNetOpts(t *testing.T, voting, bls bool) *voteNet {
	return newVoteNetWith(t, voting, bls, nil)
}

// newVoteNetWith is newVoteNetOpts with a change of the config before the chain is made.
func newVoteNetWith(t *testing.T, voting, bls bool, mutate func(*params.FastHotStuffConfig)) *voteNet {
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
	jc := &params.FastHotStuffConfig{Validators: n.vals, RoundTimeout: 500}
	if voting {
		jc.ValidatorVoteBlock, jc.Epoch = big.NewInt(1), 8
	}
	if bls {
		jc.BLSKeys = map[common.Address]params.BLSKey{}
		for a := range n.keys {
			secret, err := blst.RandKey()
			require.NoError(t, err)
			n.secrets[a] = secret
			if a != n.joiner {
				key, proof := blscert.Prove(big.NewInt(1337), a, secret)
				jc.BLSKeys[a] = params.BLSKey{Key: key, Proof: proof}
			}
		}
	}
	if mutate != nil {
		mutate(jc)
	}
	n.cfg = &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, FastHotStuff: jc}
	gspec := core.Genesis{Config: n.cfg, GasLimit: 30_000_000, Difficulty: big.NewInt(1), Mixhash: types.FastHotStuffDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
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
	b, err := New(jc, other, db, "", opts...)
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
		h.MixDigest, h.Extra, h.Difficulty = types.FastHotStuffDigest, make([]byte, types.BFTExtraVanity), big.NewInt(1)
		header(h)
		return blocks[0].WithSeal(h)
	}
	return n
}

// resolver is what the evidence check needs: the windows of the blocks of this chain.
func (n *voteNet) resolver() jevid.Resolver {
	w := dynWindows{n.b}
	adapt := func(x *Win) jevid.Window { return jevid.Window{Certs: x.Certs, Has: x.Has, Leader: x.Leader} }
	return jevid.Resolver{Codec: EvidenceCodec,
		Of: func(h common.Hash) (jevid.Window, bool) {
			x, ok := w.Of(h)
			if !ok {
				return jevid.Window{}, false
			}
			return adapt(x), true
		},
		After: func(h common.Hash) (jevid.Window, bool) {
			x, ok := w.After(h)
			if !ok {
				return jevid.Window{}, false
			}
			return adapt(x), true
		}}
}

// requireNoBadProof: no block of the chain from the head back is a bad proposal, with the windows of the chain, and a proposal of
// every one of them is no evidence either (an honest leader of a chain whose validators change is never named).
func (n *voteNet) requireNoBadProof(head *types.Block) {
	count := 0
	for h := head.Header(); h != nil && h.Number.Sign() > 0; h = n.chain.GetHeaderByHash(h.ParentHash) {
		bad, err := badProof(h, n.resolver())
		require.NoError(n.t, err, "block %d: the windows are known", h.Number)
		require.False(n.t, bad, "block %d is a good block", h.Number)
		count++
	}
	require.Greater(n.t, count, 8)
}

// stateOf is the validators after the block.
func (n *voteNet) stateOf(blk *types.Block) *jvals.State {
	st, err := n.b.stateOf(blk.Hash())
	require.NoError(n.t, err)
	return st
}

// qc is the QC of the block of the round: signed by every validator of the window which has a key here.
func (n *voteNet) qc(parent *types.Block, round uint64) *types.FastHotStuffQC {
	qc := &types.FastHotStuffQC{Round: round, Hash: parent.Hash()}
	if parent.NumberU64() == 0 {
		return qc
	}
	if n.b.sets == nil {
		vote := types.FastHotStuffVoteHash(round, parent.Hash())
		for i := 0; i < types.FastHotStuffQuorum(len(n.vals)); i++ {
			sig, err := crypto.Sign(vote.Bytes(), n.keys[n.vals[i]])
			require.NoError(n.t, err)
			qc.Sigs = append(qc.Sigs, sig)
		}
		return qc
	}
	w, err := n.b.window(n.genesis.Hash(), n.stateOf(parent).Window())
	require.NoError(n.t, err)
	set := map[common.Address][]byte{}
	vote := types.FastHotStuffVoteHash(round, parent.Hash())
	for _, a := range jvals.Union(n.stateOf(parent).Window()) {
		if n.secrets != nil && len(n.secrets) > 0 && w.Certs.BLS() {
			set[a] = n.certsOf(a, parent).SignVote(round, parent.Hash())
			continue
		}
		sig, err := crypto.Sign(vote.Bytes(), n.keys[a])
		require.NoError(n.t, err)
		set[a] = sig
	}
	jq, err := w.Certs.BuildQC(round, parent.Hash(), set)
	require.NoError(n.t, err)
	return types.FastHotStuffQCOf(jq)
}

// certsOf is the certifier of the window of the children of the parent as validator a has it, with its BLS key.
func (n *voteNet) certsOf(a common.Address, parent *types.Block) *jcert.Certifier {
	lists := n.stateOf(parent).Window()
	plain := make([][]common.Address, len(lists))
	keys := map[common.Address][]byte{}
	for i, l := range lists {
		plain[i] = l.Addrs
		for j, k := range l.Keys {
			keys[l.Addrs[j]] = k
		}
	}
	c, err := jcert.NewWindow(plain, func(x common.Address) []byte { return keys[x] }, n.genesis.Hash(), "fasthotstuff", big.NewInt(1337), a, n.secrets[a])
	require.NoError(n.t, err)
	return c.UseHashes(jcert.FastHotStuffHashes)
}

// leader is the leader of the round after the parent: from the list in effect.
func (n *voteNet) leader(parent *types.Block, round uint64) common.Address {
	if n.leaderFn != nil {
		return n.leaderFn(parent, round)
	}
	if n.b.sets == nil {
		return n.vals[round%uint64(len(n.vals))]
	}
	var st *jvals.State
	if parent.NumberU64() == 0 {
		st = n.b.sets.Genesis()
	} else {
		st = n.stateOf(parent)
	}
	eff := n.b.sets.Preview(st, round).Eff
	return eff.Addrs[round%uint64(len(eff.Addrs))]
}

// block makes the block of the round on the parent, signed by its leader. vote, when it is not nil, is the vote the header carries
// (when it is allowed: not at a checkpoint); mutate changes the extra before it is signed.
func (n *voteNet) block(parent *types.Block, parentRound, round uint64, vote *types.ValidatorVote, mutate func(*types.FastHotStuffExtra)) *types.Block {
	leader := n.leader(parent, round)
	return n.gen(parent, func(h *types.Header) {
		h.Coinbase = leader
		extra := &types.FastHotStuffExtra{Round: round, QC: n.qc(parent, parentRound)}
		if n.b.sets != nil {
			var st *jvals.State
			if parent.NumberU64() == 0 {
				st = n.b.sets.Genesis()
			} else {
				st = n.stateOf(parent)
			}
			extra.Vote, extra.Key, extra.Proof, extra.Checkpoint = n.b.sets.Prepare(st, round, leader)
		}
		if vote != nil && extra.Checkpoint == nil {
			extra.Vote, extra.Key, extra.Proof = vote, nil, nil
			if n.secrets != nil && len(n.secrets) > 0 && vote.VoteType == types.QBFTAuthVote {
				extra.Key, extra.Proof = blscert.Prove(big.NewInt(1337), vote.RecipientAddress, n.secrets[vote.RecipientAddress])
			}
		}
		if mutate != nil {
			mutate(extra)
		}
		require.NoError(n.t, types.SetFastHotStuffExtra(h, extra))
		hash, err := types.FastHotStuffSealHash(h)
		require.NoError(n.t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[leader])
		require.NoError(n.t, err)
		require.NoError(n.t, types.SetFastHotStuffExtra(h, extra))
	})
}

func (n *voteNet) insert(blocks ...*types.Block) error {
	_, err := n.chain.InsertChain(blocks)
	return err
}

func addVote(a common.Address) *types.ValidatorVote {
	return &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTAuthVote}
}

// A fifth validator is voted in by three of the four, the list changes at the checkpoint, and the blocks are checked by the rules of
// the engine all along: the QC against the window of the parent (the four, then the four and the five at the same time), the leader
// from the list in effect.
func TestVotesAddAValidatorOnARealChain(t *testing.T) {
	n := newVoteNet(t, true)
	parent, round := n.genesis, uint64(0)
	next := func(vote *types.ValidatorVote) *types.Block {
		b := n.block(parent, round, round+1, vote, nil)
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		parent, round = b, round+1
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
	// the new validator leads rounds too, and certifies: blocks keep being accepted
	led := false
	for i := 0; i < 20; i++ {
		b := next(nil)
		if b.Coinbase() == n.joiner {
			led = true
		}
	}
	require.True(t, led, "the validator which joined proposed a block, accepted by the rules of the others")

	n.requireNoBadProof(parent)

	// a node which starts cold (no cache, as after a restart) computes the same windows for every block of the chain
	other, _ := crypto.GenerateKey()
	cold, err := New(n.b.config, other, n.b.db, "")
	require.NoError(t, err)
	cold.chain = n.chain
	for h := parent.Header(); h != nil && h.Number.Sign() > 0; h = n.chain.GetHeaderByHash(h.ParentHash) {
		number := h.Number.Uint64()
		warm, err := n.b.stateOf(h.Hash())
		require.NoError(t, err)
		fresh, err := cold.stateOf(h.Hash())
		require.NoError(t, err)
		require.Equal(t, warm.Window(), fresh.Window(), "the lists after block %d", number)
		require.Equal(t, warm.Rounds, fresh.Rounds, "block %d", number)
	}
}

// A chain whose validators are fixed has none of the fields of the votes.
func TestVotesFieldsRefusedWithoutVoting(t *testing.T) {
	n := newVoteNet(t, false)
	b := n.block(n.genesis, 0, 1, nil, func(e *types.FastHotStuffExtra) { e.Vote = addVote(n.joiner) })
	require.Error(t, n.insert(b))
	b = n.block(n.genesis, 0, 1, nil, func(e *types.FastHotStuffExtra) { e.Key = []byte{1} })
	require.Error(t, n.insert(b))
	require.NoError(t, n.insert(n.block(n.genesis, 0, 1, nil, nil)))

	// a second encoding of the same extra is another hash for one signature: the votes for the block would split
	b = n.block(n.genesis, 0, 1, nil, nil)
	h := b.Header()
	h.Extra = append(append([]byte{}, h.Extra[:types.BFTExtraVanity]...), growListWith(h.Extra[types.BFTExtraVanity:], 0xc0)...)
	require.Error(t, n.insert(b.WithSeal(h)), "a trailing empty vote on a chain without votes")
}

// A header of a chain with votes is refused when its extra data is a second encoding of the same fields, or when it carries a vote
// at a checkpoint, a vote of a validator which is not the proposer's, or a vote which changes nothing.
func TestVotesHeaderRules(t *testing.T) {
	n := newVoteNet(t, true)
	// the encoding with a trailing empty field
	b := n.block(n.genesis, 0, 1, nil, nil)
	h := b.Header()
	extra, err := types.ExtractFastHotStuffExtra(h)
	require.NoError(t, err)
	enc := append([]byte{}, h.Extra[types.BFTExtraVanity:]...)
	_ = extra
	// an extra with the list header grown by one byte: 0x80 (the empty string) appended
	grown := append(append([]byte{}, h.Extra[:types.BFTExtraVanity]...), growList(enc)...)
	h.Extra = grown
	require.Error(t, n.insert(b.WithSeal(h)), "a second encoding of the same extra is another header for a signature")
	h2 := b.Header()
	h2.Extra = append(append([]byte{}, h2.Extra[:types.BFTExtraVanity]...), growListWith(enc, 0xc0)...)
	require.Error(t, n.insert(b.WithSeal(h2)), "a trailing empty vote")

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
	short := n.block(idle, 1, 2, nil, func(e *types.FastHotStuffExtra) { e.QC.Sigs = e.QC.Sigs[:1] })
	require.Error(t, n.insert(short), "a QC without a quorum")

	// a good chain to the first checkpoint, then a vote at it
	parent, round := idle, uint64(1)
	for i := 0; i < 6; i++ {
		blk := n.block(parent, round, round+1, nil, nil)
		require.NoError(t, n.insert(blk))
		parent, round = blk, round+1
	}
	cp := n.block(parent, round, round+1, nil, func(e *types.FastHotStuffExtra) {
		require.NotNil(t, e.Checkpoint, "block 8 is a checkpoint")
		e.Checkpoint = nil
	})
	require.Error(t, n.insert(cp), "a checkpoint header without its checkpoint")
	cp = n.block(parent, round, round+1, nil, func(e *types.FastHotStuffExtra) { e.Vote = addVote(n.joiner) })
	require.Error(t, n.insert(cp), "a vote at a checkpoint")
	cp = n.block(parent, round, round+1, nil, func(e *types.FastHotStuffExtra) { e.Checkpoint.Validators = append(e.Checkpoint.Validators, n.joiner) })
	require.Error(t, n.insert(cp), "a checkpoint which is not the list the rules give")
	require.NoError(t, n.insert(n.block(parent, round, round+1, nil, nil)))
}

// growList appends one empty string to the RLP list in enc: the same fields in another encoding.
func growList(enc []byte) []byte { return growListWith(enc, 0x80) }

// growListWith appends the byte (an empty string, 0x80, or an empty list, 0xc0) to the payload of the RLP list in enc.
func growListWith(enc []byte, tail byte) []byte {
	// the list header is either 0xc0+len or 0xf8+len bytes; both are rebuilt around the grown payload
	var payload []byte
	switch {
	case enc[0] >= 0xf8:
		l := int(enc[0] - 0xf7)
		payload = enc[1+l:]
	default:
		payload = enc[1:]
	}
	payload = append(append([]byte{}, payload...), tail)
	if len(payload) < 56 {
		return append([]byte{0xc0 + byte(len(payload))}, payload...)
	}
	out := []byte{0xf8, byte(len(payload))}
	if len(payload) > 255 {
		out = []byte{0xf9, byte(len(payload) >> 8), byte(len(payload))}
	}
	return append(out, payload...)
}

// tcOf is the TC of the round on the QC of the parent, signed by the validators of the list: the timeouts are checked against the
// window after the block of the QC.
func (n *voteNet) tcOf(parent *types.Block, parentRound, round uint64, signers []common.Address) *types.FastHotStuffTC {
	w, err := n.b.window(n.genesis.Hash(), n.stateOf(parent).Window())
	require.NoError(n.t, err)
	var ts []jcert.Timeout
	for _, a := range signers {
		sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(n.genesis.Hash(), round, parentRound).Bytes(), n.keys[a])
		require.NoError(n.t, err)
		ts = append(ts, jcert.Timeout{Signer: a, HighQCRound: parentRound, Sig: sig})
	}
	high := n.qc(parent, parentRound)
	jt, err := w.Certs.BuildTC(round, ts, high.AsJolteon())
	require.NoError(n.t, err)
	tc := types.FastHotStuffTCOf(jt)
	tc.HighQC = high
	return tc
}

// follower is a second node on the same genesis with an empty chain: it takes the blocks of this one in whatever batches.
func (n *voteNet) follower() *voteNet {
	f := &voteNet{t: n.t, cfg: n.cfg, keys: n.keys, vals: n.vals, joiner: n.joiner, secrets: n.secrets}
	gspec := core.Genesis{Config: n.cfg, GasLimit: 30_000_000, Difficulty: big.NewInt(1), Mixhash: types.FastHotStuffDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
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

// A batch of headers with a TC in it: the block of the QC of the TC is in the batch and not in the chain yet. The headers are valid in
// the batch as they are one at a time (a node which syncs gets batches of any cut).
func TestVotesTCInABatch(t *testing.T) {
	n := newVoteNet(t, true)
	b1 := n.block(n.genesis, 0, 1, nil, nil)
	require.NoError(t, n.insert(b1))
	b2 := n.block(b1, 1, 2, nil, nil)
	require.NoError(t, n.insert(b2))
	b3 := n.block(b2, 2, 4, nil, func(e *types.FastHotStuffExtra) { e.TC = n.tcOf(b2, 2, 3, n.vals) })
	require.NoError(t, n.insert(b3))
	b4 := n.block(b3, 4, 5, nil, nil)
	require.NoError(t, n.insert(b4))

	f := n.follower()
	require.NoError(t, f.insert(b1, b2, b3, b4), "the whole chain in one batch")
	g := n.follower()
	require.NoError(t, g.insert(b1, b2))
	require.NoError(t, g.insert(b3, b4), "the TC on a block of the chain")
	h := n.follower()
	require.NoError(t, h.insert(b1))
	require.NoError(t, h.insert(b2, b3), "the TC on the first block of the batch")
	// a TC of a block which is neither in the batch nor in the chain is an unknown ancestor and no verdict
	k := n.follower()
	require.Error(t, k.insert(b3))
}

// A TC in a header is checked against the window after the block of its highest QC, as the core does, and a node which does not
// have that block answers with an unknown ancestor and not with a verdict.
func TestVotesTCInTheHeader(t *testing.T) {
	n := newVoteNet(t, true)
	b1 := n.block(n.genesis, 0, 1, nil, nil)
	require.NoError(t, n.insert(b1))
	b2 := n.block(b1, 1, 2, nil, nil)
	require.NoError(t, n.insert(b2))

	withTC := func(tc *types.FastHotStuffTC) *types.Block {
		return n.block(b2, 2, 4, nil, func(e *types.FastHotStuffExtra) { e.TC = tc })
	}
	require.Error(t, n.insert(withTC(n.tcOf(b2, 2, 3, n.vals[:2]))), "a TC of two of four validators")
	unknown := n.tcOf(b2, 2, 3, n.vals)
	unknown.HighQC.Hash = common.Hash{9}
	err := n.insert(withTC(unknown))
	require.Error(t, err, "a TC whose highest QC is of a block this node does not have")
	require.True(t, errors.Is(err, consensus.ErrUnknownAncestor), "unknown ancestor and not a verdict: %v", err)
	// a TC of the round 0 with a hash which is not the genesis: invalid, and no block to wait for
	zero := n.tcOf(n.genesis, 0, 3, n.vals)
	zero.HighQC.Hash = common.Hash{7}
	err = n.insert(withTC(zero))
	require.Error(t, err)
	require.False(t, errors.Is(err, consensus.ErrUnknownAncestor), "a made up hash is a verdict: %v", err)
	require.NoError(t, n.insert(withTC(n.tcOf(b2, 2, 3, n.vals))), "a TC with every validator")
}

// The headers after one which does not pass get its error: a first header with an unknown parent is still an unknown ancestor for the
// rest of the batch (the chain keeps such blocks for later).
func TestVotesBatchKeepsTheFirstError(t *testing.T) {
	n := newVoteNet(t, true)
	b1 := n.block(n.genesis, 0, 1, nil, nil)
	require.NoError(t, n.insert(b1))
	b2 := n.block(b1, 1, 2, nil, nil)
	require.NoError(t, n.insert(b2))
	f := n.follower()
	_, results := f.b.VerifyHeaders(f.chain, []*types.Header{b2.Header(), b1.Header()}, []bool{true, true})
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			require.True(t, errors.Is(err, consensus.ErrUnknownAncestor), "header %d: %v", i, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("no result for header %d", i)
		}
	}
}

// The same chain with the BLS keys of the validators in the genesis: the vote of the joiner carries its key and the proof, the QCs are
// aggregates, and after the checkpoint the QC of a block needs a quorum in the two lists (the aggregate over the five).
func TestVotesAddAValidatorOnARealChainWithBLSKeys(t *testing.T) {
	n := newVoteNetOpts(t, true, true)
	parent, round := n.genesis, uint64(0)
	next := func(vote *types.ValidatorVote) *types.Block {
		b := n.block(parent, round, round+1, vote, nil)
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		parent, round = b, round+1
		return b
	}
	next(nil)
	for i := 0; i < 6 && n.stateOf(parent).Delta == nil; i++ {
		next(addVote(n.joiner))
	}
	require.NotNil(t, n.stateOf(parent).Delta, "three of four pass the vote")
	joined := false
	for i := 0; i < 40 && !joined; i++ {
		next(nil)
		joined = n.stateOf(parent).Latest().Has(n.joiner)
	}
	require.True(t, joined, "the list of a checkpoint has the new validator")
	led := false
	for i := 0; i < 20; i++ {
		b := next(nil)
		led = led || b.Coinbase() == n.joiner
		extra, err := types.ExtractFastHotStuffExtra(b.Header())
		require.NoError(t, err)
		if b.NumberU64() > 1 {
			require.Empty(t, extra.QC.Sigs, "an aggregate and a bitmap")
			require.NotEmpty(t, extra.QC.Agg)
		}
	}
	require.True(t, led, "the validator which joined proposed a block, signed with its BLS key")
	n.requireNoBadProof(parent) // the aggregates are judged by the windows with BLS keys: a good block is no bad proposal

	// a vote to add a validator without the key, or with the key of another, is refused
	m := newVoteNetOpts(t, true, true)
	bad := m.block(m.genesis, 0, 1, addVote(m.joiner), func(e *types.FastHotStuffExtra) { e.Key, e.Proof = nil, nil })
	require.Error(t, m.insert(bad), "a vote to add without a key")
	other := m.vals[0]
	bad = m.block(m.genesis, 0, 1, addVote(m.joiner), func(e *types.FastHotStuffExtra) {
		e.Key, e.Proof = blscert.Prove(big.NewInt(1337), other, m.secrets[other])
	})
	require.Error(t, m.insert(bad), "a vote to add with the key of another validator")
	require.NoError(t, m.insert(m.block(m.genesis, 0, 1, addVote(m.joiner), nil)), "the same vote with its own key and proof")
}

// A batch of headers whose first is a checkpoint with lists which are not well made, and a second which is its child: the lists are not
// taken as they are said (the process would stop), and the headers after one which does not pass are not checked.
func TestVotesBadCheckpointInABatch(t *testing.T) {
	n := newVoteNet(t, true)
	parent, round := n.genesis, uint64(0)
	var chain []*types.Block
	for parent.NumberU64() < 7 {
		b := n.block(parent, round, round+1, nil, nil)
		require.NoError(t, n.insert(b))
		chain = append(chain, b)
		parent, round = b, round+1
	}
	good := n.block(parent, round, round+1, nil, nil) // the checkpoint at block 8
	next := n.block(parent, round, round+1, nil, nil)
	require.NoError(t, n.insert(good))

	f := n.follower()
	require.NoError(t, f.insert(chain...))
	for name, bad := range map[string]func(*types.JolteonCheckpoint){
		"more keys than validators": func(c *types.JolteonCheckpoint) { c.Keys = make([][]byte, len(c.Validators)+1) },
		"no validators":             func(c *types.JolteonCheckpoint) { c.Validators = nil },
		"a validator twice":         func(c *types.JolteonCheckpoint) { c.Validators = append(c.Validators, c.Validators[0]) },
		"an effective list with keys": func(c *types.JolteonCheckpoint) {
			c.PendAt, c.Effective, c.EffectiveKeys = 8, c.Validators, make([][]byte, 9)
		},
	} {
		h := good.Header()
		extra, err := types.ExtractFastHotStuffExtra(h)
		require.NoError(t, err)
		bad(extra.Checkpoint)
		require.NoError(t, types.SetFastHotStuffExtra(h, extra))
		first := types.NewBlockWithHeader(h)
		// the child of it, with a QC of it
		ch := next.Header()
		cx, err := types.ExtractFastHotStuffExtra(ch)
		require.NoError(t, err)
		cx.QC, cx.Checkpoint = &types.FastHotStuffQC{Round: extra.Round, Hash: first.Hash()}, nil
		ch.ParentHash = first.Hash()
		ch.Number = new(big.Int).Add(first.Number(), big.NewInt(1))
		cx.Round = extra.Round + 1
		require.NoError(t, types.SetFastHotStuffExtra(ch, cx))
		second := types.NewBlockWithHeader(ch)

		_, results := f.b.VerifyHeaders(f.chain, []*types.Header{first.Header(), second.Header()}, []bool{true, true})
		for i := 0; i < 2; i++ {
			select {
			case err := <-results:
				t.Logf("%s: header %d: %v", name, i, err)
				require.Error(t, err, "%s: header %d", name, i)
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: no result for header %d", name, i)
			}
		}
	}
}

// A window of one list (the genesis' validators, before any change) takes what the certifier of the genesis makes, and the other way
// round: a chain which has votes has the same certificates as one which has not, in the form with signatures and with BLS keys (the
// label of the BLS domain and the hashes are the engine's in both).
func TestWindowOfTheGenesisListIsTheCertifierOfTheGenesis(t *testing.T) {
	for _, bls := range []bool{false, true} {
		n := newVoteNetOpts(t, true, bls)
		g := n.genesis.Hash()
		win, err := n.b.window(g, n.b.sets.Genesis().Window())
		require.NoError(t, err)
		keys := n.cfg.FastHotStuff.BLSKeys
		certOf := func(i int) *jcert.Certifier {
			c, err := jcert.New(n.vals, g, "fasthotstuff", big.NewInt(1337), keys, n.vals[i], n.secrets[n.vals[i]])
			require.NoError(t, err)
			return c.UseHashes(jcert.FastHotStuffHashes)
		}
		hash := common.HexToHash("0xabc")
		// a QC made by the certifier of the genesis is checked by the window
		votes := map[common.Address][]byte{}
		for i := 0; i < 3; i++ {
			c := certOf(i)
			if bls {
				votes[n.vals[i]] = c.SignVote(5, hash)
			} else {
				sig, err := crypto.Sign(types.FastHotStuffVoteHash(5, hash).Bytes(), n.keys[n.vals[i]])
				require.NoError(t, err)
				votes[n.vals[i]] = sig
			}
		}
		qc, err := certOf(0).BuildQC(5, hash, votes)
		require.NoError(t, err)
		require.NoError(t, win.Certs.VerifyQC(qc), "bls=%v: a QC of the certifier of the genesis, in the window", bls)
		// a QC of the window is checked by the certifier of the genesis
		back, err := win.Certs.BuildQC(5, hash, votes)
		require.NoError(t, err)
		require.NoError(t, certOf(0).VerifyQC(back), "bls=%v", bls)
		// the same for a TC
		var ts []jcert.Timeout
		for i := 0; i < 3; i++ {
			var sig []byte
			if bls {
				sig = certOf(i).SignTimeout(9, 0)
			} else {
				var err error
				sig, err = crypto.Sign(types.FastHotStuffTimeoutHash(g, 9, 0).Bytes(), n.keys[n.vals[i]])
				require.NoError(t, err)
			}
			ts = append(ts, jcert.Timeout{Signer: n.vals[i], HighQCRound: 0, Sig: sig})
		}
		genesisQC := &types.FastHotStuffQC{Hash: g}
		tc, err := certOf(0).BuildTC(9, ts, genesisQC.AsJolteon())
		require.NoError(t, err)
		require.NoError(t, win.Certs.VerifyTC(tc), "bls=%v: a TC of the certifier of the genesis, in the window", bls)
		tc2, err := win.Certs.BuildTC(9, ts, genesisQC.AsJolteon())
		require.NoError(t, err)
		require.NoError(t, certOf(0).VerifyTC(tc2), "bls=%v", bls)
		// and what is signed for Jolteon is not accepted by either
		if !bls {
			jv := map[common.Address][]byte{}
			for i := 0; i < 3; i++ {
				jsig, err := crypto.Sign(types.JolteonVoteHash(5, hash).Bytes(), n.keys[n.vals[i]])
				require.NoError(t, err)
				jv[n.vals[i]] = jsig
			}
			jq, err := certOf(0).BuildQC(5, hash, jv)
			require.NoError(t, err)
			require.Error(t, win.Certs.VerifyQC(jq), "three valid signatures of the other engine's hash")
		}
	}
}

// A TC in a header on the block which is followed by a change of the list: the timeouts are checked against the list after that
// block (a drop of validator 3 is committed by its child), its highest QC against the window of the block itself (both lists).
// Three of the four validators which stay are a TC of the list after, and not a quorum of the five before; a QC of four of the
// five before, one of them the validator which is dropped, is a QC of the window of the block and not of the list after it.
func TestVotesTCOnTheBlockBeforeAChangeOfTheList(t *testing.T) {
	n := newVoteNet(t, true)
	dropped := n.vals[3]
	parent, round := n.genesis, uint64(0)
	next := func(vote *types.ValidatorVote) *types.Block {
		b := n.block(parent, round, round+1, vote, nil)
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		parent, round = b, round+1
		return b
	}
	// the fifth validator joins and its list is in effect alone
	next(nil)
	for i := 0; i < 6 && n.stateOf(parent).Delta == nil; i++ {
		next(addVote(n.joiner))
	}
	require.NotNil(t, n.stateOf(parent).Delta)
	for i := 0; i < 60 && !(n.stateOf(parent).Latest().Has(n.joiner) && len(n.stateOf(parent).Window()) == 1); i++ {
		next(nil)
	}
	require.True(t, n.stateOf(parent).Latest().Has(n.joiner) && len(n.stateOf(parent).Window()) == 1, "the list of five is in effect")
	// the others vote it out, and the blocks go on until the block whose child commits the drop
	dropVote := &types.ValidatorVote{RecipientAddress: dropped, VoteType: types.QBFTDropVote}
	var c *types.Block
	var cRound uint64
	for i := 0; i < 80 && c == nil; i++ {
		var vote *types.ValidatorVote
		if n.leader(parent, round+1) != dropped {
			vote = dropVote
		}
		b := next(vote)
		st := n.stateOf(b)
		if len(st.Window()) == 2 && len(n.b.sets.Preview(st, st.Rounds[0]+1).Window()) == 1 {
			c, cRound = b, round
		}
	}
	require.NotNil(t, c, "a block whose child commits the change of the list")
	of := n.stateOf(c).Window()
	after := n.b.sets.Preview(n.stateOf(c), n.stateOf(c).Rounds[0]+1).Window()
	require.Len(t, jvals.Union(of), 5)
	require.Len(t, jvals.Union(after), 4)
	require.NotContains(t, jvals.Union(after), dropped)

	genesis := n.genesis.Hash()
	afterWin, err := n.b.window(genesis, after)
	require.NoError(t, err)
	ofWin, err := n.b.window(genesis, of)
	require.NoError(t, err)
	var stay []common.Address
	for _, a := range jvals.Union(after) {
		stay = append(stay, a)
	}
	qcOf := func(signers []common.Address) *types.FastHotStuffQC {
		set := map[common.Address][]byte{}
		for _, a := range signers {
			sig, err := crypto.Sign(types.FastHotStuffVoteHash(cRound, c.Hash()).Bytes(), n.keys[a])
			require.NoError(t, err)
			set[a] = sig
		}
		jq, err := ofWin.Certs.BuildQC(cRound, c.Hash(), set)
		require.NoError(t, err)
		return types.FastHotStuffQCOf(jq)
	}
	tcWith := func(certs *jcert.Certifier, high *types.FastHotStuffQC, signers []common.Address) *types.FastHotStuffTC {
		var ts []jcert.Timeout
		for _, a := range signers {
			sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(genesis, cRound+1, cRound).Bytes(), n.keys[a])
			require.NoError(t, err)
			ts = append(ts, jcert.Timeout{Signer: a, HighQCRound: cRound, Sig: sig})
		}
		jt, err := certs.BuildTC(cRound+1, ts, high.AsJolteon())
		require.NoError(t, err)
		tc := types.FastHotStuffTCOf(jt)
		tc.HighQC = high
		return tc
	}
	tcOn := func(high *types.FastHotStuffQC, signers []common.Address) *types.FastHotStuffTC {
		return tcWith(afterWin.Certs, high, signers)
	}
	withTC := func(tc *types.FastHotStuffTC) *types.Block {
		return n.block(c, cRound, cRound+2, nil, func(e *types.FastHotStuffExtra) { e.TC = tc })
	}
	// four of the five before sign the QC of the block, the dropped validator among them: a QC of the window of the block
	high := qcOf(append(append([]common.Address{}, stay[:3]...), dropped))
	require.NoError(t, verifyQC(ofWin.Certs, high))
	require.Error(t, verifyQC(afterWin.Certs, high), "the dropped validator is no validator of the list after the block")
	require.Error(t, verifyTCOnly(ofWin.Certs, tcOn(high, stay[:3])), "three are not a quorum of the five before the change")
	require.NoError(t, verifyTCOnly(afterWin.Certs, tcOn(high, stay[:3])), "and are one of the four after it")

	good := withTC(tcOn(high, stay[:3]))
	require.NoError(t, n.insert(good), "a TC of three of the four after the block, on a QC of the window of the block")
	// the dropped validator's timeout is no timeout of the list after the block, and two are too few
	two, droppedTC := withTC(tcOn(high, stay[:2])), withTC(tcWith(ofWin.Certs, high, []common.Address{stay[0], stay[1], dropped}))
	require.Error(t, n.insert(two), "two of four")
	require.Error(t, n.insert(droppedTC), "a timeout of the dropped validator")

	// the proof of a bad proposal is judged by the windows of the chain, across the change of the list: the block which holds is not
	// one, the two which the rules refuse are
	r := n.resolver()
	bad, err := badProof(good.Header(), r)
	require.NoError(t, err)
	require.False(t, bad, "a TC of the list after the block, across the change")
	for name, blk := range map[string]*types.Block{"two of four": two, "a timeout of the dropped validator": droppedTC} {
		bad, err := badProof(blk.Header(), r)
		require.NoError(t, err, name)
		require.True(t, bad, name)
	}
	n.requireNoBadProof(good)
}
