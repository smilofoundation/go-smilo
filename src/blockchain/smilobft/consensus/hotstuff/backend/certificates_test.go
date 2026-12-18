package backend

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func blsChain(from, epoch int64) func(*params.HotStuffConfig) {
	return func(cfg *params.HotStuffConfig) {
		cfg.ValidatorVoteBlock, cfg.BLSBlock, cfg.Epoch = big.NewInt(1), big.NewInt(from), uint64(epoch)
	}
}

func blsExtraOf(t *testing.T, b *types.Block) *types.BLSExtra {
	t.Helper()
	extra, err := types.ExtractBLSExtra(b.Header())
	if err != nil {
		t.Fatal(err)
	}
	return extra
}

// The chain switches to BLS certificates at block 2, votes a fifth validator in with its key, passes an epoch block which
// carries the keys, and another node takes all of it in one batch.
func TestBLSChain(t *testing.T) {
	c := newChainWith(t, 4, blsChain(2, 6))
	fifth := c.joiner()
	api := &API{chain: consensus.ToChainReader(c.chain), hotstuff: c.engine}
	all := []int{0, 1, 2}

	var blocks types.Blocks
	add := func(id int, sealers ...int) *types.Block {
		b := c.add(t, id, sealers...)
		blocks = append(blocks, b)
		return b
	}

	// also before bls-block: the vote would be dropped from that block on
	if err := api.Propose(c.addrs[fifth], true, nil, nil); err == nil {
		t.Fatal("a validator proposed without its key before bls-block")
	}
	first := add(0, all...)
	if first.Header().MixDigest != types.HotStuffDigest || len(extraOf(t, first).CommittedSeal) != 3 {
		t.Fatalf("block 1 has the form of before: %x", first.Header().MixDigest)
	}
	second := add(1, all...)
	extra := blsExtraOf(t, second)
	if second.Header().MixDigest != types.HotStuffBLSDigest || len(extra.Keys) != 4 || len(extra.Signature) != 96 ||
		len(extra.Signers) != 1 || extra.Signers[0] != 0x07 || extra.Vote != nil {
		t.Fatalf("block 2: %x %+v", second.Header().MixDigest, extra)
	}
	// the hash does not say who signed
	other := sealed(t, second, c.aggregate(second, 0, 1, 2, 3), 0)
	if other.Hash() != second.Hash() {
		t.Fatal("another quorum changed the hash of the block")
	}

	key, proof := blscert.Prove(c.genesis.Config.ChainID, c.addrs[fifth], c.secrets[fifth])
	bad, badProof := blscert.Prove(c.genesis.Config.ChainID, c.addrs[0], c.secrets[fifth])
	hkey, hproof := hexutil.Bytes(key), hexutil.Bytes(proof)
	if err := api.Propose(c.addrs[fifth], true, nil, nil); err == nil {
		t.Fatal("a validator proposed without its key")
	}
	hbad := hexutil.Bytes(badProof)
	if err := api.Propose(c.addrs[fifth], true, (*hexutil.Bytes)(&bad), &hbad); !errors.Is(err, valvote.ErrInvalidVote) {
		t.Fatalf("a proof for another address: %v", err)
	}
	if err := api.Propose(c.addrs[fifth], true, &hkey, &hproof); err != nil {
		t.Fatal(err)
	}
	add(0, all...)
	add(1, all...)
	fifthBlock := add(2, all...)
	extra = blsExtraOf(t, fifthBlock)
	if extra.Vote == nil || len(extra.Vote.Key) != 48 || len(extra.Vote.Proof) != 96 || len(extra.Validators) != 5 || len(extra.Keys) != 0 {
		t.Fatalf("block 5: %+v", extra)
	}
	state, err := api.GetVotes(nil)
	if err != nil || len(state.Keys) != 5 || string(state.Keys[4]) != string(key) {
		t.Fatalf("keys after the vote: %v %+v", err, state)
	}

	sixth := add(3, 0, 1, 2, fifth) // the epoch block
	extra = blsExtraOf(t, sixth)
	if len(extra.Keys) != 5 || string(extra.Keys[4]) != string(key) || extra.Vote != nil {
		t.Fatalf("epoch block: %+v", extra)
	}
	seventh := add(fifth, 1, 2, 3, fifth)
	if got := blsExtraOf(t, seventh).Signers; len(got) != 1 || got[0] != 0x1e {
		t.Fatalf("bitmap of validators 1 to 4: %x", got)
	}

	// a node which starts verifies them as one batch
	cold := c.copy(t)
	headers := make([]*types.Header, len(blocks))
	for i, b := range blocks {
		headers[i] = b.Header()
	}
	abort, results := cold.engine.VerifyHeaders(cold.chain, headers, make([]bool, len(headers)))
	defer close(abort)
	for i := range headers {
		if err := <-results; err != nil {
			t.Fatalf("header %d of the batch: %v", i+1, err)
		}
	}
	if _, err := cold.chain.InsertChain(blocks); err != nil {
		t.Fatal(err)
	}
	// what the core of a node gets for the next height
	committee, err := c.engine.Certificates(8)
	if err != nil || len(committee.Keys) != 5 || committee.Secret == nil {
		t.Fatalf("certificates of block 8: %v %+v", err, committee)
	}
	if committee, err := c.engine.Certificates(1); committee != nil || err != nil {
		t.Fatalf("certificates before the block: %v %v", committee, err)
	}
}

// Headers of the BLS chain which are not as they have to be.
func TestBLSHeadersRefused(t *testing.T) {
	c := newChainWith(t, 4, blsChain(2, 6))
	c.add(t, 0, 0, 1, 2)
	c.add(t, 1, 0, 1, 2) // block 2
	parent := c.chain.GetBlockByHash(c.chain.CurrentBlock().Hash())
	block := c.by(t, parent, 2)
	good := c.aggregate(block, 0, 0, 1, 2)
	if err := c.verify(sealed(t, block, good, 0)); err != nil {
		t.Fatal(err)
	}
	change := func(f func(*types.BLSExtra)) *types.Block {
		h := block.Header()
		extra, err := types.ExtractBLSExtra(h)
		if err != nil {
			t.Fatal(err)
		}
		f(extra)
		if err := types.SetBLSExtra(h, extra); err != nil {
			t.Fatal(err)
		}
		changed := block.WithSeal(h)
		return sealed(t, changed, c.aggregate(changed, 0, 0, 1, 2), 0)
	}
	quorum := c.aggregate(block, 0, 0, 1)
	for name, b := range map[string]struct {
		block *types.Block
		want  error
	}{
		"two signers":           {sealed(t, block, quorum, 0), types.ErrInvalidCommittedSeals},
		"a bitmap which lies":   {sealed(t, block, [][]byte{good[0], {0x0e}}, 0), types.ErrInvalidCommittedSeals},
		"another round":         {sealed(t, block, good, 1), types.ErrInvalidCommittedSeals},
		"keys in a plain block": {change(func(e *types.BLSExtra) { e.Keys = [][]byte{{1}} }), valvote.ErrKeys},
		"a key without its proof": {change(func(e *types.BLSExtra) {
			e.Vote = &types.BLSVote{RecipientAddress: common.Address{9}, VoteType: types.QBFTAuthVote, Key: make([]byte, 48), Proof: make([]byte, 96)}
		}), valvote.ErrInvalidVote},
		"no seals": {block, types.ErrEmptyCommittedSeals},
	} {
		if err := c.verify(b.block); !errors.Is(err, b.want) {
			t.Errorf("%s: %v, want %v", name, err, b.want)
		}
	}
	// the header of before under the old digest at a height of the certificates
	old := block.Header()
	old.MixDigest = types.HotStuffDigest
	if err := types.SetQBFTExtra(old, &types.QBFTExtra{Validators: c.addrs, CommittedSeal: [][]byte{}}); err != nil {
		t.Fatal(err)
	}
	if err := c.verify(block.WithSeal(old)); !errors.Is(err, errInvalidMixDigest) {
		t.Fatalf("the form of before: %v", err)
	}

	// the first block of the certificates carries the keys of the config and no others
	d := newChainWith(t, 4, blsChain(1, 6))
	first := d.next(t, d.chain.Genesis())
	h := first.Header()
	extra, _ := types.ExtractBLSExtra(h)
	extra.Keys[0], extra.Keys[1] = extra.Keys[1], extra.Keys[0]
	if err := types.SetBLSExtra(h, extra); err != nil {
		t.Fatal(err)
	}
	swapped := first.WithSeal(h)
	if err := d.verify(sealed(t, swapped, d.aggregate(swapped, 0, 0, 1, 2), 0)); !errors.Is(err, valvote.ErrKeys) {
		t.Fatalf("keys of the config in another order: %v", err)
	}
}

// What the engine refuses to start with.
func TestBLSConfig(t *testing.T) {
	c := newChainWith(t, 4, blsChain(2, 6))
	cfg := c.genesis.Config
	option := WithBLS(cfg.ChainID, c.secrets[0])
	try := func(change func(*params.HotStuffConfig), options ...Option) error {
		h := *cfg.HotStuff
		h.BLSKeys = map[common.Address]params.BLSKey{}
		for a, k := range cfg.HotStuff.BLSKeys {
			h.BLSKeys[a] = k
		}
		change(&h)
		_, err := New(&h, c.keys[0], c.engine.db, nil, "", options...)
		return err
	}
	if err := try(func(*params.HotStuffConfig) {}, option); err != nil {
		t.Fatal(err)
	}
	if err := try(func(*params.HotStuffConfig) {}); err == nil {
		t.Error("without the key of the node")
	}
	if err := try(func(h *params.HotStuffConfig) { h.BLSBlock = new(big.Int) }, option); err == nil {
		t.Error("certificates at the genesis block")
	}
	if err := try(func(h *params.HotStuffConfig) { h.BLSKeys[c.addrs[1]] = h.BLSKeys[c.addrs[2]] }, option); !errors.Is(err, blscert.ErrProof) {
		t.Errorf("the key and proof of another validator: %v", err)
	}
	// one BLS key for two validators, each with its own proof
	if err := try(func(h *params.HotStuffConfig) {
		key, proof := blscert.Prove(cfg.ChainID, c.addrs[1], c.secrets[2])
		h.BLSKeys[c.addrs[1]] = params.BLSKey{Key: key, Proof: proof}
	}, option); err == nil {
		t.Error("two validators with one key")
	}
	// a node whose BLS key is not the one registered for its address has none to sign with
	c.add(t, 0, 0, 1, 2)
	other, err := New(cfg.HotStuff, c.keys[0], c.engine.db, nil, "", WithBLS(cfg.ChainID, c.secrets[1]))
	if err != nil {
		t.Fatal(err)
	}
	parent := c.chain.GetHeaderByNumber(1)
	if committee, err := other.committee(c.chain, parent, nil); err != nil || committee.Secret != nil {
		t.Fatalf("a key which is not registered: %v %+v", err, committee)
	}
	if committee, err := c.engine.committee(c.chain, parent, nil); err != nil || committee.Secret == nil {
		t.Fatalf("the registered key: %v %+v", err, committee)
	}
	// a validator of the set has no key: the first block of the certificates cannot be made
	d := newChainWith(t, 4, func(h *params.HotStuffConfig) {
		h.BLSBlock, h.BLSKeys = big.NewInt(1), map[common.Address]params.BLSKey{}
	})
	header := &types.Header{ParentHash: d.chain.Genesis().Hash(), Number: big.NewInt(1)}
	if err := d.engine.Prepare(d.chain, header); !errors.Is(err, valvote.ErrKeys) {
		t.Errorf("prepared without the keys: %v", err)
	}
}
