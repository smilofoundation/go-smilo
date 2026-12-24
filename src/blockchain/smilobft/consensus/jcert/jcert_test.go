package jcert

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
	keys    []*ecdsa.PrivateKey
	vals    []common.Address
	secrets []blst.SecretKey
	bls     map[common.Address]params.BLSKey
	genesis common.Hash
}

func newNet(t testing.TB, n int) *net {
	g := &net{bls: map[common.Address]params.BLSKey{}, genesis: common.HexToHash("0x1234")}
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

// certifier of the validator i (it holds its key)
func (g *net) certifier(t testing.TB, i int) *Certifier {
	c, err := New(g.vals, g.genesis, "test", chainID, g.bls, g.vals[i], g.secrets[i])
	require.NoError(t, err)
	return c
}

func (g *net) plain(t testing.TB) *Certifier {
	c, err := New(g.vals, g.genesis, "test", chainID, nil, common.Address{}, nil)
	require.NoError(t, err)
	return c
}

func (g *net) votes(t testing.TB, round uint64, hash common.Hash, who ...int) map[common.Address][]byte {
	out := map[common.Address][]byte{}
	for _, i := range who {
		c := g.certifier(t, i)
		sig := c.SignVote(round, hash)
		require.NotNil(t, sig)
		signer, err := c.VoteSigner(round, hash, sig, g.vals[i])
		require.NoError(t, err)
		require.Equal(t, g.vals[i], signer)
		out[g.vals[i]] = sig
	}
	return out
}

func TestQCOfAQuorum(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7, 9, 10, 100} {
		g := newNet(t, n)
		c := g.certifier(t, 0)
		q := types.JolteonQuorum(n)
		who := make([]int, q)
		for i := range who {
			who[i] = i
		}
		hash := common.HexToHash("0xabc")
		qc, err := c.BuildQC(5, hash, g.votes(t, 5, hash, who...))
		require.NoError(t, err)
		assert.Empty(t, qc.Sigs)
		assert.NoError(t, c.VerifyQC(qc), "n=%d", n)
		if q > 1 {
			short, err := c.BuildQC(5, hash, g.votes(t, 5, hash, who[1:]...))
			require.NoError(t, err)
			assert.Error(t, c.VerifyQC(short), "one short, n=%d", n)
		}
		// the form with signatures does not accept it, and the reverse
		assert.Error(t, qc.Verify(g.vals))
	}
}

func TestQCIsForItsRoundAndBlock(t *testing.T) {
	g := newNet(t, 4)
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	qc, err := c.BuildQC(5, hash, g.votes(t, 5, hash, 0, 1, 2))
	require.NoError(t, err)
	require.NoError(t, c.VerifyQC(qc))
	other := *qc
	other.Round = 6
	assert.Error(t, c.VerifyQC(&other), "another round")
	other = *qc
	other.Hash = common.HexToHash("0xdef")
	assert.Error(t, c.VerifyQC(&other), "another block")
	// the bitmap names other validators: the order is the join with the keys
	other = *qc
	other.Signers = []byte{0b1110}
	assert.Error(t, c.VerifyQC(&other), "other signers")
	// a bit beyond the validators, a bitmap of the wrong size
	other = *qc
	other.Signers = []byte{qc.Signers[0] | 0x10}
	assert.Error(t, c.VerifyQC(&other), "a bit beyond the set")
	other.Signers = []byte{qc.Signers[0], 0}
	assert.Error(t, c.VerifyQC(&other), "a longer bitmap")
	other = *qc
	other.Signers = nil
	assert.Error(t, c.VerifyQC(&other))
	other = *qc
	other.Agg = nil
	assert.Error(t, c.VerifyQC(&other))
	// with signatures as well: neither form accepts both
	other = *qc
	other.Sigs = [][]byte{{1}}
	assert.Error(t, c.VerifyQC(&other))
	// another chain, another engine
	d := *g
	foreign, err := New(d.vals, d.genesis, "other", chainID, d.bls, d.vals[0], d.secrets[0])
	require.NoError(t, err)
	assert.Error(t, foreign.VerifyQC(qc), "another engine")
	foreign, err = New(d.vals, common.HexToHash("0x99"), "test", chainID, d.bls, d.vals[0], d.secrets[0])
	require.NoError(t, err)
	assert.Error(t, foreign.VerifyQC(qc), "another genesis")
}

func TestTheOtherFormIsRefused(t *testing.T) {
	g := newNet(t, 4)
	plain := g.plain(t)
	bls := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	qc, err := bls.BuildQC(5, hash, g.votes(t, 5, hash, 0, 1, 2))
	require.NoError(t, err)
	assert.Error(t, plain.VerifyQC(qc), "a BLS QC on a chain with signatures")
	// a QC with signatures on a BLS chain
	old := &types.JolteonQC{Round: 5, Hash: hash, Sigs: [][]byte{{1}, {2}, {3}}}
	assert.Error(t, bls.VerifyQC(old))
	// an empty slice which is not nil is another encoding of a QC with signatures: refused by the form with signatures
	a, err := rlp.EncodeToBytes(&types.JolteonQC{Round: 5, Hash: hash})
	require.NoError(t, err)
	b, err := rlp.EncodeToBytes(&types.JolteonQC{Round: 5, Hash: hash, Agg: []byte{}})
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
	var decoded types.JolteonQC
	require.NoError(t, rlp.DecodeBytes(b, &decoded))
	assert.NotNil(t, decoded.Agg)
	assert.Error(t, decoded.Verify(g.vals))
}

func TestVoteSigner(t *testing.T) {
	g := newNet(t, 4)
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	sig := g.certifier(t, 1).SignVote(5, hash)
	s, err := c.VoteSigner(5, hash, sig, g.vals[1])
	require.NoError(t, err)
	assert.Equal(t, g.vals[1], s)
	_, err = c.VoteSigner(5, hash, sig, g.vals[2])
	assert.True(t, errors.Is(err, ErrSigner), "a vote which names another validator")
	_, err = c.VoteSigner(5, hash, sig, common.Address{1})
	assert.True(t, errors.Is(err, ErrSigner), "a stranger")
	_, err = c.VoteSigner(6, hash, sig, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "another round")
	_, err = c.VoteSigner(5, common.Hash{1}, sig, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner), "another block")
	_, err = c.VoteSigner(5, hash, []byte{1, 2, 3}, g.vals[1])
	assert.True(t, errors.Is(err, ErrSigner))
	// a timeout signature is not a vote
	to := g.certifier(t, 1).SignTimeout(5, 3)
	_, err = c.VoteSigner(5, hash, to, g.vals[1])
	assert.Error(t, err)
	// the form with signatures: the message names nobody
	plain := g.plain(t)
	_, err = plain.VoteSigner(5, hash, make([]byte, 65), g.vals[0])
	assert.True(t, errors.Is(err, ErrSigner))
}

func (g *net) timeouts(t testing.TB, round uint64, rounds map[int]uint64) []Timeout {
	var out []Timeout
	for i, r := range rounds {
		c := g.certifier(t, i)
		out = append(out, Timeout{Signer: g.vals[i], HighQCRound: r, Sig: c.SignTimeout(round, r)})
	}
	return out
}

func TestTCGroups(t *testing.T) {
	g := newNet(t, 7) // quorum 5
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	qc3, err := c.BuildQC(3, hash, g.votes(t, 3, hash, 0, 1, 2, 3, 4))
	require.NoError(t, err)
	// two groups: round 3 (three validators) and round 0 (two validators)
	tc, err := c.BuildTC(9, g.timeouts(t, 9, map[int]uint64{0: 3, 1: 3, 2: 3, 3: 0, 4: 0}), qc3)
	require.NoError(t, err)
	assert.Empty(t, tc.Entries)
	require.Len(t, tc.Groups, 2)
	assert.Less(t, tc.Groups[0].HighQCRound, tc.Groups[1].HighQCRound)
	assert.NoError(t, c.VerifyTC(tc))
	assert.Equal(t, uint64(3), tc.MaxHighQCRound())
	// the form with signatures does not take it
	assert.Error(t, tc.Verify(g.vals, g.genesis))

	// one validator short
	short, err := c.BuildTC(9, g.timeouts(t, 9, map[int]uint64{0: 3, 1: 3, 2: 3, 3: 0}), qc3)
	require.NoError(t, err)
	assert.Error(t, c.VerifyTC(short))
	// the QC of the TC is not the highest named
	bad := *tc
	bad.HighQC = &types.JolteonQC{Round: 0, Hash: g.genesis}
	assert.Error(t, c.VerifyTC(&bad))
	// a group which names a round at or above the round of the TC
	late, err := c.BuildTC(3, g.timeouts(t, 3, map[int]uint64{0: 0, 1: 0, 2: 0, 3: 0, 4: 0}), &types.JolteonQC{Round: 0, Hash: g.genesis})
	require.NoError(t, err)
	require.NoError(t, c.VerifyTC(late))
	late.Groups[0].HighQCRound = 3
	assert.Error(t, c.VerifyTC(late))
	// the groups in another order, or the same round twice
	swapped := *tc
	swapped.Groups = []types.JolteonTimeoutGroup{tc.Groups[1], tc.Groups[0]}
	assert.Error(t, c.VerifyTC(&swapped))
	dup := *tc
	dup.Groups = []types.JolteonTimeoutGroup{tc.Groups[0], tc.Groups[0]}
	assert.Error(t, c.VerifyTC(&dup))
	// a validator in two groups counts once
	twice := *tc
	over, err := c.BuildTC(9, g.timeouts(t, 9, map[int]uint64{0: 3, 1: 3, 2: 3, 3: 3, 4: 3}), qc3)
	require.NoError(t, err)
	zero, err := c.BuildTC(9, g.timeouts(t, 9, map[int]uint64{0: 0, 1: 0}), qc3)
	require.NoError(t, err)
	twice.Groups = []types.JolteonTimeoutGroup{zero.Groups[0], over.Groups[0]}
	assert.Error(t, c.VerifyTC(&twice))
	// a group signed for another round
	other, err := c.BuildTC(10, g.timeouts(t, 10, map[int]uint64{0: 3, 1: 3, 2: 3, 3: 0, 4: 0}), qc3)
	require.NoError(t, err)
	moved := *tc
	moved.Groups = other.Groups
	assert.Error(t, c.VerifyTC(&moved))
	// a timeout of the genesis QC only
	gen, err := c.BuildTC(2, g.timeouts(t, 2, map[int]uint64{0: 0, 1: 0, 2: 0, 3: 0, 4: 0}), &types.JolteonQC{Round: 0, Hash: g.genesis})
	require.NoError(t, err)
	assert.NoError(t, c.VerifyTC(gen))
	gen.HighQC.Agg = []byte{1}
	assert.Error(t, c.VerifyTC(gen), "the genesis QC with junk")
}

func TestTheMaximumNumberOfGroups(t *testing.T) {
	g := newNet(t, 7)
	c := g.certifier(t, 0)
	rounds := map[int]uint64{}
	for i := 0; i < 7; i++ {
		rounds[i] = uint64(i)
	}
	hash := common.HexToHash("0xabc")
	qc6, err := c.BuildQC(6, hash, g.votes(t, 6, hash, 0, 1, 2, 3, 4))
	require.NoError(t, err)
	tc, err := c.BuildTC(20, g.timeouts(t, 20, rounds), qc6)
	require.NoError(t, err)
	assert.Len(t, tc.Groups, 7)
	assert.NoError(t, c.VerifyTC(tc))
}

func TestNewRefuses(t *testing.T) {
	g := newNet(t, 4)
	try := func(mut func(m map[common.Address]params.BLSKey), id *big.Int) error {
		m := map[common.Address]params.BLSKey{}
		for k, v := range g.bls {
			m[k] = v
		}
		mut(m)
		_, err := New(g.vals, g.genesis, "test", id, m, common.Address{}, nil)
		return err
	}
	assert.NoError(t, try(func(map[common.Address]params.BLSKey) {}, chainID))
	assert.Error(t, try(func(map[common.Address]params.BLSKey) {}, nil), "no chain id")
	assert.Error(t, try(func(m map[common.Address]params.BLSKey) { delete(m, g.vals[0]) }, chainID), "a validator without a key")
	assert.Error(t, try(func(m map[common.Address]params.BLSKey) { m[common.Address{9}] = m[g.vals[0]] }, chainID), "a key for a stranger")
	assert.Error(t, try(func(m map[common.Address]params.BLSKey) { m[g.vals[1]] = m[g.vals[0]] }, chainID), "one key for two validators")
	assert.Error(t, try(func(m map[common.Address]params.BLSKey) {
		k := m[g.vals[0]]
		k.Proof = m[g.vals[1]].Proof
		m[g.vals[0]] = k
	}, chainID), "a proof of another key")
	assert.Error(t, try(func(map[common.Address]params.BLSKey) {}, big.NewInt(1)), "the proof is for another chain")
	// a key which was registered for another validator
	assert.Error(t, try(func(m map[common.Address]params.BLSKey) {
		m[g.vals[0]], m[g.vals[1]] = m[g.vals[1]], m[g.vals[0]]
	}, chainID))
}

func TestOnlyTheRegisteredKeySigns(t *testing.T) {
	g := newNet(t, 4)
	own, err := blst.RandKey()
	require.NoError(t, err)
	c, err := New(g.vals, g.genesis, "test", chainID, g.bls, g.vals[0], own)
	require.NoError(t, err)
	assert.False(t, c.CanSign())
	assert.Nil(t, c.SignVote(1, common.Hash{1}))
	assert.True(t, g.certifier(t, 2).CanSign())
	// the key of another validator: the votes name this node and would count for nobody, so it signs nothing
	other, err := New(g.vals, g.genesis, "test", chainID, g.bls, g.vals[1], g.secrets[0])
	require.NoError(t, err)
	assert.False(t, other.CanSign(), "a node signs with the key registered for another validator")
	assert.Nil(t, other.SignTimeout(1, 0))
}

// A TC whose groups cannot make a quorum costs no pairing: the groups here have garbage aggregates, and the TC is refused for its
// count of signers, not for an aggregate which does not hold (which would be the first pairing).
func TestTCBelowQuorumCostsNoPairing(t *testing.T) {
	g := newNet(t, 100)
	c := g.certifier(t, 0)
	qc, err := c.BuildQC(5, common.HexToHash("0xabc"), g.votes(t, 5, common.HexToHash("0xabc"), 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66))
	require.NoError(t, err)
	tc := &types.JolteonTC{Round: 50, HighQC: qc}
	for i := 0; i < 33; i++ {
		bitmap := make([]byte, 13)
		bitmap[i/8] |= 1 << (i % 8)
		tc.Groups = append(tc.Groups, types.JolteonTimeoutGroup{HighQCRound: uint64(i + 1), Agg: make([]byte, 96), Signers: bitmap})
	}
	err = c.VerifyTC(tc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeouts for 100 validators")
}

func TestQCCostAndSize(t *testing.T) {
	g := newNet(t, 100)
	c := g.certifier(t, 0)
	hash := common.HexToHash("0xabc")
	who := make([]int, types.JolteonQuorum(100))
	for i := range who {
		who[i] = i
	}
	qc, err := c.BuildQC(5, hash, g.votes(t, 5, hash, who...))
	require.NoError(t, err)
	enc, err := rlp.EncodeToBytes(qc)
	require.NoError(t, err)
	assert.Less(t, len(enc), 200, "a QC of 100 validators is one aggregate and a bitmap")
}

func (g *net) key(t testing.TB, i int) *ecdsa.PrivateKey { return g.keys[i] }
