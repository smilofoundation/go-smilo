package jcert

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A certifier of Fast-HotStuff signs and checks what Fast-HotStuff signs, not what Jolteon signs: the BLS message of a vote or a
// timeout is made from the hash of its own engine, so a signature for one is none for the other even with one label and one key.
func TestFastHotStuffHashesAreItsOwn(t *testing.T) {
	g := newNet(t, 4)
	hash := common.HexToHash("0xabc")
	jol := g.certifier(t, 1)
	fast := g.certifier(t, 1).UseHashes(FastHotStuffHashes)
	fastVerifier := g.certifier(t, 0).UseHashes(FastHotStuffHashes)
	jolVerifier := g.certifier(t, 0)

	vote := fast.SignVote(5, hash)
	require.NotNil(t, vote)
	s, err := fastVerifier.VoteSigner(5, hash, vote, g.vals[1])
	require.NoError(t, err)
	assert.Equal(t, g.vals[1], s)
	_, err = jolVerifier.VoteSigner(5, hash, vote, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a Fast-HotStuff vote is no Jolteon vote")
	_, err = fastVerifier.VoteSigner(5, hash, jol.SignVote(5, hash), g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a Jolteon vote is no Fast-HotStuff vote")

	to := fast.SignTimeout(5, 3)
	s, err = fastVerifier.TimeoutSigner(5, 3, to, g.vals[1])
	require.NoError(t, err)
	assert.Equal(t, g.vals[1], s)
	_, err = jolVerifier.TimeoutSigner(5, 3, to, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a Fast-HotStuff timeout is no Jolteon timeout")
	_, err = fastVerifier.TimeoutSigner(5, 3, jol.SignTimeout(5, 3), g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "a Jolteon timeout is no Fast-HotStuff timeout")

	// a QC which a Fast-HotStuff certifier makes holds for it and for no Jolteon one
	votes := map[common.Address][]byte{}
	for _, i := range []int{0, 1, 2} {
		votes[g.vals[i]] = g.certifier(t, i).UseHashes(FastHotStuffHashes).SignVote(5, hash)
	}
	qc, err := fastVerifier.BuildQC(5, hash, votes)
	require.NoError(t, err)
	require.NoError(t, fastVerifier.VerifyQC(qc))
	assert.Error(t, jolVerifier.VerifyQC(qc), "the aggregate is of another message")
}

// The ECDSA signer check of the family: a signature of Fast-HotStuff recovers with its hash.
func TestFastHotStuffECDSASigner(t *testing.T) {
	g := newNet(t, 4)
	hash := common.HexToHash("0xabc")
	plain := g.plain(t).UseHashes(FastHotStuffHashes)
	sig, err := crypto.Sign(types.FastHotStuffVoteHash(5, hash).Bytes(), g.keys[2])
	require.NoError(t, err)
	s, err := plain.VoteSigner(5, hash, sig, common.Address{})
	require.NoError(t, err)
	assert.Equal(t, g.vals[2], s)
	other := g.plain(t)
	s, err = other.VoteSigner(5, hash, sig, common.Address{})
	require.NoError(t, err)
	assert.NotEqual(t, g.vals[2], s, "with Jolteon's hash the signature recovers to a stranger")
}

// The certifier of Fast-HotStuff in the form with signatures accepts what the checks of the engine's own types accept, and refuses
// what they refuse: the engine used those before it used the certifier for this form. A sweep over certificates which hold, which
// are short, which have a signature twice, of a stranger, of another round, of the other family's hash, and a TC with its
// highest QC wrong.
func TestFastHotStuffECDSAFormMatchesTheTypes(t *testing.T) {
	g := newNet(t, 7)
	stranger, err := crypto.GenerateKey()
	require.NoError(t, err)
	plain := g.plain(t).UseHashes(FastHotStuffHashes)
	hash := common.HexToHash("0xabc")
	voteSig := func(i int, round uint64, fast bool) []byte {
		h := types.FastHotStuffVoteHash(round, hash)
		if !fast {
			h = types.JolteonVoteHash(round, hash)
		}
		sig, err := crypto.Sign(h.Bytes(), g.keys[i])
		require.NoError(t, err)
		return sig
	}
	strangerSig, err := crypto.Sign(types.FastHotStuffVoteHash(5, hash).Bytes(), stranger)
	require.NoError(t, err)

	cases := map[string][][]byte{
		"a quorum":        {voteSig(0, 5, true), voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true)},
		"all":             {voteSig(0, 5, true), voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true), voteSig(5, 5, true), voteSig(6, 5, true)},
		"one short":       {voteSig(0, 5, true), voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true)},
		"twice":           {voteSig(0, 5, true), voteSig(0, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true)},
		"a stranger":      {strangerSig, voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true)},
		"another round":   {voteSig(0, 6, true), voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true)},
		"jolteon hash":    {voteSig(0, 5, false), voteSig(1, 5, false), voteSig(2, 5, false), voteSig(3, 5, false), voteSig(4, 5, false)},
		"a garbage entry": {{1, 2, 3}, voteSig(1, 5, true), voteSig(2, 5, true), voteSig(3, 5, true), voteSig(4, 5, true)},
		"none":            nil,
	}
	for name, sigs := range cases {
		qc := &types.FastHotStuffQC{Round: 5, Hash: hash, Sigs: sigs}
		want := qc.Verify(g.vals)
		got := plain.VerifyQC(qc.AsJolteon())
		assert.Equal(t, want == nil, got == nil, "QC %s: types %v, certifier %v", name, want, got)
	}
	// a QC with the BLS fields is the other form
	assert.Error(t, plain.VerifyQC((&types.FastHotStuffQC{Round: 5, Hash: hash, Agg: []byte{1}, Signers: []byte{1}}).AsJolteon()))

	timeout := func(i int, round, high uint64, fast bool) types.FastHotStuffTimeout {
		h := types.FastHotStuffTimeoutHash(g.genesis, round, high)
		if !fast {
			h = types.JolteonTimeoutHash(g.genesis, round, high)
		}
		sig, err := crypto.Sign(h.Bytes(), g.keys[i])
		require.NoError(t, err)
		return types.FastHotStuffTimeout{HighQCRound: high, Sig: sig}
	}
	qc3 := &types.FastHotStuffQC{Round: 3, Hash: hash, Sigs: cases["a quorum"]}
	genesisQC := &types.FastHotStuffQC{Hash: g.genesis}
	tcs := map[string]*types.FastHotStuffTC{
		"a quorum at 3":  {Round: 9, HighQC: qc3, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 3, true), timeout(1, 9, 3, true), timeout(2, 9, 3, true), timeout(3, 9, 3, true), timeout(4, 9, 0, true)}},
		"at genesis":     {Round: 9, HighQC: genesisQC, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 0, true), timeout(1, 9, 0, true), timeout(2, 9, 0, true), timeout(3, 9, 0, true), timeout(4, 9, 0, true)}},
		"short":          {Round: 9, HighQC: qc3, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 3, true), timeout(1, 9, 3, true), timeout(2, 9, 3, true), timeout(3, 9, 3, true)}},
		"twice":          {Round: 9, HighQC: qc3, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 3, true), timeout(0, 9, 3, true), timeout(2, 9, 3, true), timeout(3, 9, 3, true), timeout(4, 9, 3, true)}},
		"jolteon hash":   {Round: 9, HighQC: qc3, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 3, false), timeout(1, 9, 3, false), timeout(2, 9, 3, false), timeout(3, 9, 3, false), timeout(4, 9, 3, false)}},
		"qc not highest": {Round: 9, HighQC: genesisQC, Entries: []types.FastHotStuffTimeout{timeout(0, 9, 3, true), timeout(1, 9, 3, true), timeout(2, 9, 3, true), timeout(3, 9, 3, true), timeout(4, 9, 3, true)}},
		"high round up":  {Round: 3, HighQC: qc3, Entries: []types.FastHotStuffTimeout{timeout(0, 3, 3, true), timeout(1, 3, 3, true), timeout(2, 3, 3, true), timeout(3, 3, 3, true), timeout(4, 3, 3, true)}},
	}
	for name, tc := range tcs {
		want := tc.Verify(g.vals, g.genesis)
		got := plain.VerifyTC(tc.AsJolteon())
		assert.Equal(t, want == nil, got == nil, "TC %s: types %v, certifier %v", name, want, got)
	}
}
