package monadcert

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

var chainID = big.NewInt(2017)

type net struct {
	certs   map[int]*Certifier
	keys    []*ecdsa.PrivateKey
	vals    []common.Address
	secrets []blst.SecretKey
	bls     map[common.Address]params.BLSKey
	genesis common.Hash
}

func newNet(t testing.TB, n int) *net {
	g := &net{certs: map[int]*Certifier{}, bls: map[common.Address]params.BLSKey{}, genesis: common.HexToHash("0x1234")}
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		require.NoError(t, err)
		a := crypto.PubkeyToAddress(k.PublicKey)
		s, err := blst.RandKey()
		require.NoError(t, err)
		key, proof := blscert.Prove(chainID, a, s)
		g.keys = append(g.keys, k)
		g.vals = append(g.vals, a)
		g.secrets = append(g.secrets, s)
		g.bls[a] = params.BLSKey{Key: key, Proof: proof}
	}
	return g
}

func (g *net) certifier(t testing.TB, i int) *Certifier {
	if c, ok := g.certs[i]; ok {
		return c
	}
	c, err := New(g.vals, g.genesis, chainID, g.bls, g.vals[i], g.secrets[i])
	require.NoError(t, err)
	g.certs[i] = c
	return c
}

func (g *net) chain(t testing.TB) types.MonadChain {
	return types.MonadChain{Validators: g.vals, Genesis: g.genesis, Certs: g.certifier(t, 0)}
}

func (g *net) votes(t testing.TB, view uint64, hash common.Hash, who ...int) map[common.Address][]byte {
	out := map[common.Address][]byte{}
	for _, i := range who {
		c := g.certifier(t, i)
		sig := c.SignVote(view, hash)
		require.NotNil(t, sig)
		signer, err := c.VoteSigner(view, hash, sig, g.vals[i])
		require.NoError(t, err)
		require.Equal(t, g.vals[i], signer)
		out[g.vals[i]] = sig
	}
	return out
}

func (g *net) qc(t testing.TB, view uint64, hash common.Hash, who ...int) *types.MonadQC {
	qc, err := g.certifier(t, 0).BuildQC(view, hash, g.votes(t, view, hash, who...))
	require.NoError(t, err)
	return qc
}

func (g *net) nec(t testing.TB, view, qcView uint64, who ...int) *types.MonadNEC {
	nes := map[common.Address][]byte{}
	for _, i := range who {
		nes[g.vals[i]] = g.certifier(t, i).SignNE(view, qcView)
	}
	n, err := g.certifier(t, 0).BuildNEC(view, qcView, nes)
	require.NoError(t, err)
	return n
}

// timeouts of the validators i with the views of per[i] = {tip view, QC view}
func (g *net) timeouts(t testing.TB, view uint64, per map[int][2]uint64) []Timeout {
	var out []Timeout
	for i := 0; i < len(g.vals); i++ {
		v, ok := per[i]
		if !ok {
			continue
		}
		out = append(out, Timeout{Signer: g.vals[i], TipView: v[0], QCView: v[1], Sig: g.certifier(t, i).SignTimeout(view, v[0], v[1])})
	}
	return out
}

// header of the block of the view with the QC of its parent, sealed by the leader of the view (an ECDSA seal, as on every chain).
func (g *net) header(t testing.TB, number int64, view uint64, qc *types.MonadQC) *types.Header {
	h := &types.Header{Number: big.NewInt(number), ParentHash: qc.BlockHash, MixDigest: types.MonadDigest, Difficulty: big.NewInt(1), Extra: make([]byte, types.BFTExtraVanity)}
	e := &types.MonadExtra{BlockView: view, QC: qc}
	require.NoError(t, types.SetMonadExtra(h, e))
	hash, err := types.MonadSealHash(h)
	require.NoError(t, err)
	e.Seal, err = crypto.Sign(hash.Bytes(), g.keys[int(view%uint64(len(g.keys)))])
	require.NoError(t, err)
	require.NoError(t, types.SetMonadExtra(h, e))
	return h
}

func (g *net) tip(t testing.TB, number int64, view uint64, qc *types.MonadQC, tc *types.MonadTC, nec *types.MonadNEC) *types.MonadTip {
	tip := &types.MonadTip{Header: g.header(t, number, view, qc), View: view, TC: tc, NEC: nec}
	var err error
	tip.Sig, err = crypto.Sign(tip.ProposalID().Bytes(), g.keys[int(view%uint64(len(g.keys)))])
	require.NoError(t, err)
	return tip
}

func (g *net) tcOf(t testing.TB, view uint64, per map[int][2]uint64) *types.MonadTC {
	tc, err := g.certifier(t, 0).BuildTC(view, g.timeouts(t, view, per))
	require.NoError(t, err)
	return tc
}

func (g *net) genesisQC() *types.MonadQC { return &types.MonadQC{BlockHash: g.genesis} }

func TestNewRefusesBadKeys(t *testing.T) {
	g := newNet(t, 4)
	_, err := New(g.vals, g.genesis, chainID, nil, common.Address{}, nil)
	assert.Error(t, err)
	_, err = New(g.vals, g.genesis, nil, g.bls, common.Address{}, nil)
	assert.Error(t, err)
	short := map[common.Address]params.BLSKey{}
	for _, a := range g.vals[:3] {
		short[a] = g.bls[a]
	}
	_, err = New(g.vals, g.genesis, chainID, short, common.Address{}, nil)
	assert.Error(t, err)
	// a proof of another validator
	bad := map[common.Address]params.BLSKey{}
	for _, a := range g.vals {
		bad[a] = g.bls[a]
	}
	bad[g.vals[0]] = params.BLSKey{Key: g.bls[g.vals[0]].Key, Proof: g.bls[g.vals[1]].Proof}
	_, err = New(g.vals, g.genesis, chainID, bad, common.Address{}, nil)
	assert.Error(t, err)
	// one key for two validators
	dup := map[common.Address]params.BLSKey{}
	for _, a := range g.vals {
		dup[a] = g.bls[a]
	}
	dup[g.vals[1]] = g.bls[g.vals[0]]
	_, err = New(g.vals, g.genesis, chainID, dup, common.Address{}, nil)
	assert.Error(t, err)
	// a validator twice
	_, err = New(append(append([]common.Address{}, g.vals...), g.vals[0]), g.genesis, chainID, g.bls, common.Address{}, nil)
	assert.Error(t, err)
}

func TestOnlyTheRegisteredKeySigns(t *testing.T) {
	g := newNet(t, 4)
	c, err := New(g.vals, g.genesis, chainID, g.bls, g.vals[0], g.secrets[1]) // the key of another validator
	require.NoError(t, err)
	assert.False(t, c.CanSign())
	assert.Nil(t, c.SignVote(3, common.Hash{1}))
	assert.Nil(t, c.SignTimeout(3, 0, 2))
	assert.Nil(t, c.SignNE(3, 1))
	assert.True(t, g.certifier(t, 2).CanSign())
}

func TestQCOfAQuorum(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7, 10, 100} {
		g := newNet(t, n)
		c := g.certifier(t, 0)
		q := types.JolteonQuorum(n)
		who := make([]int, q)
		for i := range who {
			who[i] = i
		}
		hash := common.HexToHash("0xabc")
		qc := g.qc(t, 5, hash, who...)
		assert.Empty(t, qc.Sigs)
		assert.NoError(t, c.VerifyQC(qc), "n=%d", n)
		assert.NoError(t, g.chain(t).VerifyQC(qc), "n=%d", n)
		if q > 1 {
			short := g.qc(t, 5, hash, who[1:]...)
			assert.Error(t, c.VerifyQC(short), "one short, n=%d", n)
		}
		wrong := *qc
		wrong.BlockHash = common.HexToHash("0xdef")
		assert.Error(t, c.VerifyQC(&wrong), "another block")
		other := *qc
		other.View = 6
		assert.Error(t, c.VerifyQC(&other), "another view")
	}
}

func TestQCFormAndGenesis(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	hash := common.HexToHash("0xabc")
	qc := g.qc(t, 5, hash, 0, 1, 2)
	require.NoError(t, chain.VerifyQC(qc))

	// signatures on a BLS chain, aggregate and signatures together, no signers, no aggregate
	ecdsaQC := &types.MonadQC{View: 5, BlockHash: hash}
	for _, k := range g.keys[:3] {
		sig, _ := crypto.Sign(types.MonadVoteHash(5, hash).Bytes(), k)
		ecdsaQC.Sigs = append(ecdsaQC.Sigs, sig)
	}
	assert.Error(t, chain.VerifyQC(ecdsaQC), "a QC of signatures on a BLS chain")
	both := *qc
	both.Sigs = ecdsaQC.Sigs
	assert.Error(t, chain.VerifyQC(&both), "both forms")
	noSigners := *qc
	noSigners.Signers = nil
	assert.Error(t, chain.VerifyQC(&noSigners))
	noAgg := *qc
	noAgg.Agg = nil
	assert.Error(t, chain.VerifyQC(&noAgg))

	// the same QC on a chain without BLS refuses the BLS fields, and a QC of signatures with BLS fields
	plain := types.MonadChain{Validators: g.vals, Genesis: g.genesis}
	assert.Error(t, plain.VerifyQC(qc), "a BLS QC on a chain without BLS keys")
	require.NoError(t, plain.VerifyQC(ecdsaQC))
	junk := *ecdsaQC
	junk.Agg = []byte{}
	assert.Error(t, plain.VerifyQC(&junk), "an empty aggregate (not nil) on a QC of signatures")
	junk = *ecdsaQC
	junk.Signers = []byte{0xff}
	assert.Error(t, plain.VerifyQC(&junk))

	// the genesis QC: plain at view 0 on both chains, never with junk
	assert.NoError(t, chain.VerifyQC(g.genesisQC()))
	assert.NoError(t, plain.VerifyQC(g.genesisQC()))
	gj := g.genesisQC()
	gj.Agg = []byte{1}
	assert.Error(t, chain.VerifyQC(gj))
	assert.False(t, gj.IsGenesis(g.genesis))
	gj = g.genesisQC()
	gj.Signers = []byte{}
	assert.False(t, gj.IsGenesis(g.genesis))
}

func TestNEC(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	n := g.nec(t, 9, 6, 0, 1, 2)
	assert.NoError(t, chain.VerifyNEC(n))
	assert.Error(t, chain.VerifyNEC(g.nec(t, 9, 6, 0, 1)), "two of four")
	other := *n
	other.HighTipQCView = 5
	assert.Error(t, chain.VerifyNEC(&other))
	other = *n
	other.View = 10
	assert.Error(t, chain.VerifyNEC(&other))
	// what it says: the QC view of the tip is below the view before
	assert.Error(t, chain.VerifyNEC(g.nec(t, 9, 8, 0, 1, 2)))
	// the other form
	mixed := *n
	mixed.Sigs = [][]byte{{1}}
	assert.Error(t, chain.VerifyNEC(&mixed))
	plain := types.MonadChain{Validators: g.vals, Genesis: g.genesis}
	assert.Error(t, plain.VerifyNEC(n), "a BLS NEC on a chain without BLS keys")
}

func TestSignersAreChecked(t *testing.T) {
	g := newNet(t, 4)
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	sig := g.certifier(t, 1).SignVote(5, hash)
	s, err := c.VoteSigner(5, hash, sig, g.vals[1])
	require.NoError(t, err)
	assert.Equal(t, g.vals[1], s)
	_, err = c.VoteSigner(5, hash, sig, g.vals[2])
	assert.True(t, errors.Is(err, ErrSigner), "a vote which names another validator")
	_, err = c.VoteSigner(5, hash, sig, common.Address{})
	assert.True(t, errors.Is(err, ErrSigner), "no name")
	_, err = c.VoteSigner(5, hash, sig, common.Address{9})
	assert.True(t, errors.Is(err, ErrSigner), "a stranger")
	_, err = c.VoteSigner(6, hash, sig, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "another view")
	_, err = c.VoteSigner(5, hash, sig[:len(sig)-1], g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a short signature")

	// a signature of one kind is not one of another: a vote is not a timeout or a no-endorsement, whatever the numbers
	_, err = c.TimeoutSigner(5, 0, 4, sig, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner))
	_, err = c.NESigner(5, 3, sig, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner))
	ne := g.certifier(t, 1).SignNE(5, 3)
	_, err = c.VoteSigner(5, hash, ne, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner))
	_, err = c.TimeoutSigner(5, 0, 3, ne, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a no-endorsement is not a timeout")
	to := g.certifier(t, 1).SignTimeout(5, 0, 3)
	_, err = c.NESigner(5, 3, to, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a timeout is not a no-endorsement")

	// the same keys on another chain (another genesis): not valid
	other, err := New(g.vals, common.HexToHash("0x9999"), chainID, g.bls, g.vals[1], g.secrets[1])
	require.NoError(t, err)
	_, err = c.VoteSigner(5, hash, other.SignVote(5, hash), g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a vote of another chain")
}

// A signature of the engines of the same family is not one of MonadBFT: the label of the domain tells them apart.
func TestOtherLabelDoesNotVerify(t *testing.T) {
	// the label is part of what every validator of a chain signs: changing it would split every chain with BLS keys
	assert.Equal(t, "monadbft", Label)
	g := newNet(t, 4)
	hash := common.HexToHash("0xabc")
	for _, label := range []string{"hotstuff", "jolteon", "chainedhotstuff", "fasthotstuff", "qbft", "zbft", ""} {
		domain := blscert.DomainFor(label, chainID, g.genesis)
		msg := blscert.Message(domain, types.MonadVoteHash(5, hash).Bytes())
		sig := g.secrets[1].Sign(msg).Marshal()
		_, err := g.certifier(t, 0).VoteSigner(5, hash, sig, g.vals[1])
		assert.True(t, errors.Is(err, ErrSigner), "label %q", label)
	}
}

func TestTCGroups(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	hash := common.HexToHash("0xaa")
	qc7 := g.qc(t, 7, hash, 0, 1, 2)

	// timeouts of view 8: two with the QC of view 7, one with the QC of view 6; the high QC is the one of view 7
	tc := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 6}})
	tc.HighQC = qc7
	require.Len(t, tc.Groups, 2)
	assert.Empty(t, tc.Entries)
	assert.NoError(t, tc.Verify(chain))

	// the ECDSA form on this chain, and this form on a chain without BLS keys, and the two together
	plain := types.MonadChain{Validators: g.vals, Genesis: g.genesis}
	assert.Error(t, tc.Verify(plain), "groups on a chain without BLS keys")
	ecdsaTC := &types.MonadTC{View: 8, HighQC: qc7}
	for i, k := range g.keys[:3] {
		qv := uint64(7)
		if i == 2 {
			qv = 6
		}
		sig, _ := crypto.Sign(types.MonadTimeoutHash(g.genesis, 8, 0, qv).Bytes(), k)
		ecdsaTC.Entries = append(ecdsaTC.Entries, types.MonadTimeout{QCView: qv, Sig: sig})
	}
	assert.Error(t, ecdsaTC.Verify(chain), "signatures on a BLS chain")
	both := *tc
	both.Entries = ecdsaTC.Entries
	assert.Error(t, both.Verify(chain), "both forms")

	// a quorum is needed: two of four
	few := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}})
	few.HighQC = qc7
	assert.Error(t, few.Verify(chain))

	// the quorum is the signers of all the groups, none twice: one validator in two groups with different pairs
	twice := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}})
	twice.HighQC = qc7
	extra := g.tcOf(t, 8, map[int][2]uint64{0: {0, 6}, 2: {0, 6}})
	// the validator 0 signed both pairs: the bitmaps overlap
	twice.Groups = append([]types.MonadTimeoutGroup{extra.Groups[0]}, twice.Groups...)
	assert.Error(t, twice.Verify(chain), "a signer in two groups")

	// the order of the groups, an empty group, a bitmap of the wrong size, a repeated pair
	rev := *tc
	rev.Groups = []types.MonadTimeoutGroup{tc.Groups[1], tc.Groups[0]}
	assert.Error(t, rev.Verify(chain), "groups out of order")
	dupPair := *tc
	dupPair.Groups = []types.MonadTimeoutGroup{tc.Groups[0], tc.Groups[0]}
	assert.Error(t, dupPair.Verify(chain), "a pair twice")
	// the same pair in two groups with signers which do not overlap: each group verifies, and the pair has two encodings
	one := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}})
	other := g.tcOf(t, 8, map[int][2]uint64{2: {0, 7}})
	samePair := *tc
	samePair.Groups = []types.MonadTimeoutGroup{one.Groups[0], other.Groups[0]}
	samePair.HighQC = qc7
	assert.Error(t, samePair.Verify(chain), "a pair in two groups")
	merged := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 7}})
	merged.HighQC = qc7
	assert.NoError(t, merged.Verify(chain), "the same signers in one group")
	empty := *tc
	empty.Groups = append([]types.MonadTimeoutGroup{}, tc.Groups...)
	empty.Groups[0].Signers = []byte{0}
	assert.Error(t, empty.Verify(chain), "a group without signers")
	size := *tc
	size.Groups = append([]types.MonadTimeoutGroup{}, tc.Groups...)
	size.Groups[0].Signers = []byte{tc.Groups[0].Signers[0], 0}
	assert.Error(t, size.Verify(chain), "a bitmap of another size")
	noGroups := *tc
	noGroups.Groups = []types.MonadTimeoutGroup{}
	assert.Error(t, noGroups.Verify(chain), "no groups")
	tooMany := *tc
	tooMany.Groups = make([]types.MonadTimeoutGroup, 5)
	assert.Error(t, tooMany.Verify(chain), "more groups than validators")

	// the aggregate of a group is for its pair: swap the pairs
	swapped := *tc
	swapped.Groups = append([]types.MonadTimeoutGroup{}, tc.Groups...)
	swapped.Groups[0].QCView, swapped.Groups[1].QCView = swapped.Groups[1].QCView, swapped.Groups[0].QCView
	assert.Error(t, swapped.Verify(chain), "pairs which the signers did not sign")
	view := *tc
	view.View = 9
	assert.Error(t, view.Verify(chain), "another view")
}

func TestTCRules(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	hash := common.HexToHash("0xaa")
	qc7 := g.qc(t, 7, hash, 0, 1, 2)
	qc6 := g.qc(t, 6, common.HexToHash("0xbb"), 0, 1, 2)

	// the high QC is the highest of the groups
	tc := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 6}, 2: {0, 6}})
	tc.HighQC = qc6
	assert.Error(t, tc.Verify(chain), "a high QC which is not the highest")
	tc.HighQC = qc7
	assert.NoError(t, tc.Verify(chain))
	tc.HighTip = &types.MonadTip{}
	assert.Error(t, tc.Verify(chain), "a high tip and a high QC")
	tc.HighTip, tc.HighQC = nil, nil
	assert.Error(t, tc.Verify(chain), "neither")

	// the QC of a timeout is below the tip of the same timeout, and the views are below the view of the TC
	bad := g.tcOf(t, 8, map[int][2]uint64{0: {5, 6}, 1: {5, 6}, 2: {5, 6}})
	bad.HighQC = qc6
	assert.Error(t, bad.Verify(chain), "a QC of the view of the tip or later")
	bad = g.tcOf(t, 8, map[int][2]uint64{0: {0, 8}, 1: {0, 8}, 2: {0, 8}})
	bad.HighQC = g.qc(t, 8, hash, 0, 1, 2)
	assert.Error(t, bad.Verify(chain), "a QC of the view of the TC")
	bad = g.tcOf(t, 8, map[int][2]uint64{0: {9, 6}, 1: {9, 6}, 2: {9, 6}})
	bad.HighQC = qc6
	assert.Error(t, bad.Verify(chain), "a tip above the view of the TC")

	// a high tip: the tip of view 9 over the QC of view 7, timeouts of view 10
	tip := g.tip(t, 9, 9, qc7, g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 7}}), nil)
	tip.TC.HighQC = qc7
	require.NoError(t, chain.VerifyFreshTip(tip))
	hi := g.tcOf(t, 10, map[int][2]uint64{0: {9, 7}, 1: {9, 7}, 2: {0, 7}})
	hi.HighTip = tip
	assert.NoError(t, hi.Verify(chain))
	// a tip of the same view with a higher QC than the one of the high tip, in another group
	higher := g.tcOf(t, 10, map[int][2]uint64{0: {9, 7}, 1: {9, 8}, 2: {9, 7}})
	higher.HighTip = tip
	assert.Error(t, higher.Verify(chain), "a timeout of the same tip view with a higher QC")
	// a high tip which is not the highest: a timeout of a tip of a view above it
	notHighest := g.tcOf(t, 10, map[int][2]uint64{0: {9, 7}, 1: {9, 7}, 2: {10, 7}})
	notHighest.HighTip = tip
	assert.Error(t, notHighest.Verify(chain), "a tip above the high tip")
	// a high tip which is not the one of any timeout
	none := g.tcOf(t, 10, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 7}})
	none.HighTip = tip
	assert.Error(t, none.Verify(chain), "a high tip which no timeout names")
}

func TestFreshTipWithNEC(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	qc6 := g.qc(t, 6, common.HexToHash("0xbb"), 0, 1, 2)
	// the tip of view 9 over the QC of view 6, with the NEC of view 9 for the QC view 6
	tip := g.tip(t, 8, 9, qc6, nil, g.nec(t, 9, 6, 0, 1, 2))
	assert.NoError(t, chain.VerifyFreshTip(tip))
	// the NEC of another QC view
	assert.Error(t, chain.VerifyFreshTip(g.tip(t, 8, 9, qc6, nil, g.nec(t, 9, 5, 0, 1, 2))))
	// the header QC of the other form (signatures) on a BLS chain
	ecdsaQC := &types.MonadQC{View: 6, BlockHash: qc6.BlockHash}
	for _, k := range g.keys[:3] {
		sig, _ := crypto.Sign(types.MonadVoteHash(6, ecdsaQC.BlockHash).Bytes(), k)
		ecdsaQC.Sigs = append(ecdsaQC.Sigs, sig)
	}
	assert.Error(t, chain.VerifyFreshTip(g.tip(t, 8, 9, ecdsaQC, nil, g.nec(t, 9, 6, 0, 1, 2))), "an ECDSA header QC in a BLS tip")
	// a NEC of signatures in a BLS tip
	ecdsaNEC := &types.MonadNEC{View: 9, HighTipQCView: 6}
	for _, k := range g.keys[:3] {
		sig, _ := crypto.Sign(types.MonadNEHash(g.genesis, 9, 6).Bytes(), k)
		ecdsaNEC.Sigs = append(ecdsaNEC.Sigs, sig)
	}
	assert.Error(t, chain.VerifyFreshTip(g.tip(t, 8, 9, qc6, nil, ecdsaNEC)), "an ECDSA NEC in a BLS tip")
}

func TestHeaderQCAndCanonicalExtra(t *testing.T) {
	g := newNet(t, 4)
	chain := g.chain(t)
	qc := g.qc(t, 6, common.HexToHash("0xbb"), 0, 1, 2)
	h := g.header(t, 7, 7, qc)
	assert.NoError(t, chain.VerifyHeaderQC(h))
	extra, err := types.CanonicalMonadExtra(h)
	require.NoError(t, err)
	assert.Equal(t, uint64(7), extra.BlockView)
	assert.Equal(t, qc.Signers, extra.QC.Signers)
	// a header whose parent is not the one the QC is for
	h.ParentHash = common.Hash{1}
	assert.Error(t, chain.VerifyHeaderQC(h))

	// an extra which decodes and does not re-encode: one more empty item after the QC's fields
	h2 := g.header(t, 7, 7, qc)
	raw := h2.Extra[types.BFTExtraVanity:]
	var items []rlp.RawValue
	require.NoError(t, rlp.DecodeBytes(raw, &items))
	_, err = types.CanonicalMonadExtra(h2)
	require.NoError(t, err)
	h2.Extra = append(h2.Extra[:len(h2.Extra):len(h2.Extra)], 0x80)
	_, err = types.CanonicalMonadExtra(h2)
	assert.Error(t, err, "a trailing byte")
}

func TestBuiltCertificatesRoundTrip(t *testing.T) {
	g := newNet(t, 7)
	chain := g.chain(t)
	qc := g.qc(t, 12, common.HexToHash("0xcc"), 0, 2, 3, 5, 6)
	b, err := rlp.EncodeToBytes(qc)
	require.NoError(t, err)
	var back types.MonadQC
	require.NoError(t, rlp.DecodeBytes(b, &back))
	assert.NoError(t, chain.VerifyQC(&back))
	tc := g.tcOf(t, 13, map[int][2]uint64{0: {0, 12}, 1: {0, 12}, 2: {0, 11}, 3: {0, 10}, 4: {0, 12}})
	tc.HighQC = qc
	b, err = rlp.EncodeToBytes(tc)
	require.NoError(t, err)
	var tcBack types.MonadTC
	require.NoError(t, rlp.DecodeBytes(b, &tcBack))
	assert.NoError(t, tcBack.Verify(chain))
}

// What can be refused without a pairing is refused without one (the certifier counts the signatures it checks), and a certificate which
// holds costs one pairing for each aggregate: a QC or an NEC one, a TC one for each group.
func TestCheapChecksCostNoPairing(t *testing.T) {
	g := newNet(t, 4)
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xaa")
	qc7 := g.qc(t, 7, hash, 0, 1, 2)
	cost := func(f func()) uint64 { before := c.Pairings(); f(); return c.Pairings() - before }

	assert.Equal(t, uint64(1), cost(func() { assert.NoError(t, c.VerifyQC(qc7)) }), "a QC")
	nec := g.nec(t, 9, 6, 0, 1, 2)
	assert.Equal(t, uint64(1), cost(func() { assert.NoError(t, c.VerifyNEC(nec)) }), "an NEC")
	tc := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 6}})
	require.Len(t, tc.Groups, 2)
	assert.Equal(t, uint64(2), cost(func() { _, err := c.VerifyTimeouts(tc); assert.NoError(t, err) }), "a TC of two groups")

	// the signature of a vote: a stranger, or an address which is not a validator, costs nothing; a validator costs one
	sig := c.SignVote(5, hash)
	assert.Equal(t, uint64(0), cost(func() { _, err := c.VoteSigner(5, hash, sig, common.Address{9}); assert.Error(t, err) }), "a signer which is no validator")
	assert.Equal(t, uint64(0), cost(func() { _, err := c.VoteSigner(5, hash, sig, common.Address{}); assert.Error(t, err) }), "the zero signer")
	assert.Equal(t, uint64(1), cost(func() { _, err := c.VoteSigner(5, hash, sig, g.vals[1]); assert.Error(t, err) }), "a validator which did not sign")

	// a certificate which is refused for its shape: no pairing
	noPairing := func(name string, f func() error) {
		before := c.Pairings()
		assert.Error(t, f(), name)
		assert.Equal(t, before, c.Pairings(), "%s costs a pairing", name)
	}
	other := *qc7
	other.Agg = nil
	noPairing("a QC without the aggregate", func() error { return c.VerifyQC(&other) })
	withSigs := *qc7
	withSigs.Sigs = [][]byte{{1}}
	noPairing("a QC of both forms", func() error { return c.VerifyQC(&withSigs) })
	short := *qc7
	short.Signers = []byte{0}
	assert.Error(t, c.VerifyQC(&short)) // a bitmap of no signer is refused by the check of the quorum, after the form
	rev := *tc
	rev.Groups = []types.MonadTimeoutGroup{tc.Groups[1], tc.Groups[0]}
	noPairing("groups out of order", func() error { _, err := c.VerifyTimeouts(&rev); return err })
	samePair := *tc
	one := g.tcOf(t, 8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}})
	two := g.tcOf(t, 8, map[int][2]uint64{2: {0, 7}})
	samePair.Groups = []types.MonadTimeoutGroup{one.Groups[0], two.Groups[0]}
	noPairing("a pair in two groups", func() error { _, err := c.VerifyTimeouts(&samePair); return err })
	overlap := *tc
	extra := g.tcOf(t, 8, map[int][2]uint64{0: {0, 6}, 2: {0, 6}})
	overlap.Groups = []types.MonadTimeoutGroup{extra.Groups[0], tc.Groups[1]}
	noPairing("a validator in two groups", func() error { _, err := c.VerifyTimeouts(&overlap); return err })
	empty := *tc
	empty.Groups = append([]types.MonadTimeoutGroup{}, tc.Groups...)
	empty.Groups[0].Signers = []byte{0}
	noPairing("a group without signers", func() error { _, err := c.VerifyTimeouts(&empty); return err })
	many := *tc
	many.Groups = make([]types.MonadTimeoutGroup, len(g.vals)+1)
	noPairing("more groups than validators", func() error { _, err := c.VerifyTimeouts(&many); return err })
	noPairing("no groups", func() error { _, err := c.VerifyTimeouts(&types.MonadTC{View: 8}); return err })
}
