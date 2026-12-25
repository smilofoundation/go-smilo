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
