package types

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A chain without BLS keys refuses every certificate which has a field of the BLS form, even an empty one which is not nil, and the
// extra data of a header has to be the one encoding of what it says.
func TestMonadECDSAFormRefusesTheBLSFields(t *testing.T) {
	s := newMonadSet(t, 4)
	hash := common.HexToHash("0xaa")
	qc := s.qc(t, 5, hash, 0, 1, 2)
	require.NoError(t, s.chain.VerifyQC(qc))

	for name, mut := range map[string]func(*MonadQC){
		"agg":          func(q *MonadQC) { q.Agg = []byte{1} },
		"empty agg":    func(q *MonadQC) { q.Agg = []byte{} },
		"signers":      func(q *MonadQC) { q.Signers = []byte{7} },
		"empty signer": func(q *MonadQC) { q.Signers = []byte{} },
	} {
		c := *qc
		mut(&c)
		assert.Error(t, s.chain.VerifyQC(&c), name)
		assert.True(t, c.HasBLS(), name)
	}

	nec := s.nec(9, 6, 0, 1, 2)
	require.NoError(t, nec.Verify(s.chain.Validators, s.chain.Genesis))
	n := *nec
	n.Agg = []byte{}
	assert.Error(t, n.Verify(s.chain.Validators, s.chain.Genesis))
	n = *nec
	n.Signers = []byte{1}
	assert.Error(t, n.Verify(s.chain.Validators, s.chain.Genesis))
	assert.Error(t, s.chain.VerifyNEC(&n))

	tc := &MonadTC{View: 8, HighQC: s.qc(t, 7, hash, 0, 1, 2), Entries: s.entries(8, map[int][2]uint64{0: {0, 7}, 1: {0, 7}, 2: {0, 7}})}
	require.NoError(t, tc.Verify(s.chain))
	g := *tc
	g.Groups = []MonadTimeoutGroup{}
	assert.Error(t, g.Verify(s.chain), "an empty list of groups, not nil")
	g.Groups = []MonadTimeoutGroup{{TipView: 0, QCView: 7, Agg: []byte{1}, Signers: []byte{1}}}
	assert.Error(t, g.Verify(s.chain))

	// the genesis QC with junk is not the genesis QC
	gen := &MonadQC{BlockHash: s.chain.Genesis}
	assert.True(t, gen.IsGenesis(s.chain.Genesis))
	gen.Agg = []byte{}
	assert.False(t, gen.IsGenesis(s.chain.Genesis))
	assert.Error(t, s.chain.VerifyQC(gen))
	gen = &MonadQC{BlockHash: s.chain.Genesis, Signers: []byte{}}
	assert.False(t, gen.IsGenesis(s.chain.Genesis))
}

func TestCanonicalMonadExtraRefusesTrailingBytes(t *testing.T) {
	s := newMonadSet(t, 4)
	qc := s.qc(t, 5, common.HexToHash("0xaa"), 0, 1, 2)
	h := s.header(t, 6, 6, qc)
	_, err := CanonicalMonadExtra(h)
	require.NoError(t, err)
	// an empty item in the list of the QC decodes (an optional field) and encodes as nothing: the header would have a second encoding
	h.Extra = append(h.Extra[:len(h.Extra):len(h.Extra)], 0x80)
	_, err = ExtractMonadExtra(h)
	assert.Error(t, err, "a trailing byte does not decode as a MonadExtra")
	_, err = CanonicalMonadExtra(h)
	assert.Error(t, err)

	// an empty, not nil, aggregate inside the QC: it decodes as the form of signatures with an extra byte, and is not canonical
	h2 := s.header(t, 6, 6, qc)
	extra, err := ExtractMonadExtra(h2)
	require.NoError(t, err)
	extra.QC.Agg = []byte{}
	require.NoError(t, SetMonadExtra(h2, extra))
	back, err := ExtractMonadExtra(h2)
	require.NoError(t, err)
	assert.NotNil(t, back.QC.Agg, "an empty string is read as an empty slice, not nil")
	// the QC of the header then has a BLS field: it is refused by the form check
	assert.Error(t, s.chain.VerifyHeaderQC(h2))
}
