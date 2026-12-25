package types

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The BLS fields are trailing and optional: a QC and a TC of a chain without BLS keys encode as they always did, and an explicit
// empty slice (not nil) is a different encoding, so the conversions to the type of consensus/jcert keep nil as nil.
func TestFastHotStuffBLSFieldsAreOptional(t *testing.T) {
	_, qc, tc, _ := fastGoldenObjects(t)
	enc, err := rlp.EncodeToBytes(qc)
	require.NoError(t, err)
	var back FastHotStuffQC
	require.NoError(t, rlp.DecodeBytes(enc, &back))
	assert.Nil(t, back.Agg)
	assert.Nil(t, back.Signers)

	agg := &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: []byte{1, 2, 3}, Signers: []byte{7}}
	assert.True(t, agg.HasBLS())
	assert.False(t, qc.HasBLS())
	enc2, err := rlp.EncodeToBytes(agg)
	require.NoError(t, err)
	var back2 FastHotStuffQC
	require.NoError(t, rlp.DecodeBytes(enc2, &back2))
	assert.Equal(t, agg.Agg, back2.Agg)
	assert.Equal(t, agg.Signers, back2.Signers)
	assert.Empty(t, back2.Sigs)
	again, err := rlp.EncodeToBytes(&back2)
	require.NoError(t, err)
	assert.Equal(t, enc2, again, "the certificate which was decoded encodes to the bytes it came from")

	// the signature form on a BLS chain and the aggregate form on a chain of signatures are refused by Verify
	addrs, _ := fastGoldenKeys(t)
	assert.Error(t, agg.Verify(addrs))
	withBoth := *qc
	withBoth.Agg = []byte{1}
	assert.Error(t, withBoth.Verify(addrs))
	assert.NoError(t, qc.Verify(addrs))
	genesis := common.HexToHash("0x1234")
	bls := &FastHotStuffTC{Round: 8, HighQC: qc, Groups: []FastHotStuffTimeoutGroup{{HighQCRound: 7, Agg: []byte{1}, Signers: []byte{1}}}}
	assert.Error(t, bls.Verify(addrs, genesis), "groups on a chain of signatures")
	assert.NoError(t, tc.Verify(addrs, genesis))
}

// The conversions share the slices and keep nil: a copy would turn nil into empty (or the other way) and change the encoding.
func TestFastHotStuffConversionsKeepTheForm(t *testing.T) {
	_, qc, tc, _ := fastGoldenObjects(t)
	back := FastHotStuffQCOf(qc.AsJolteon())
	assert.Equal(t, qc, back)
	assert.Nil(t, back.Agg)
	assert.Nil(t, back.Signers)
	tcBack := FastHotStuffTCOf(tc.AsJolteon())
	assert.Equal(t, tc, tcBack)
	assert.Nil(t, tcBack.Groups)

	agg := &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: []byte{1, 2, 3}, Signers: []byte{7}}
	j := agg.AsJolteon()
	assert.Nil(t, j.Sigs)
	assert.True(t, bytes.Equal(agg.Agg, j.Agg) && bytes.Equal(agg.Signers, j.Signers))
	assert.Equal(t, agg, FastHotStuffQCOf(j))

	groups := &FastHotStuffTC{Round: 8, HighQC: agg, Groups: []FastHotStuffTimeoutGroup{{HighQCRound: 3, Agg: []byte{1}, Signers: []byte{3}}, {HighQCRound: 5, Agg: []byte{2}, Signers: []byte{4}}}}
	assert.Equal(t, uint64(5), groups.MaxHighQCRound(), "the groups count for the highest QC round")
	assert.Nil(t, groups.AsJolteon().Entries)
	assert.Equal(t, groups, FastHotStuffTCOf(groups.AsJolteon()))
	assert.Nil(t, (*FastHotStuffQC)(nil).AsJolteon())
	assert.Nil(t, (*FastHotStuffTC)(nil).AsJolteon())
	assert.Nil(t, FastHotStuffQCOf(nil))
	assert.Nil(t, FastHotStuffTCOf(nil))

	// the encoding of a converted certificate is the one of the original
	for _, v := range []interface{}{qc, agg, tc, groups} {
		a, err := rlp.EncodeToBytes(v)
		require.NoError(t, err)
		var b []byte
		switch x := v.(type) {
		case *FastHotStuffQC:
			b, err = rlp.EncodeToBytes(FastHotStuffQCOf(x.AsJolteon()))
		case *FastHotStuffTC:
			b, err = rlp.EncodeToBytes(FastHotStuffTCOf(x.AsJolteon()))
		}
		require.NoError(t, err)
		assert.Equal(t, a, b)
	}
}

// The genesis QC has no aggregate either.
func TestFastHotStuffGenesisQCHasNoBLS(t *testing.T) {
	g := common.HexToHash("0x1234")
	assert.True(t, (&FastHotStuffQC{Hash: g}).IsGenesis(g))
	assert.False(t, (&FastHotStuffQC{Hash: g, Agg: []byte{1}}).IsGenesis(g))
	assert.False(t, (&FastHotStuffQC{Hash: g, Signers: []byte{1}}).IsGenesis(g))
}

// Whatever decodes as a QC or a TC converts and decodes again to the same: no byte string makes a certificate which the engine and
// jcert would read differently.
func FuzzFastHotStuffCertificateConversion(f *testing.F) {
	_, qc, tc, _ := fastGoldenObjects(&testing.T{})
	for _, v := range []interface{}{qc, tc, &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: []byte{1}, Signers: []byte{1}}} {
		b, _ := rlp.EncodeToBytes(v)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var q FastHotStuffQC
		if rlp.DecodeBytes(data, &q) == nil {
			a, _ := rlp.EncodeToBytes(&q)
			b, err := rlp.EncodeToBytes(FastHotStuffQCOf(q.AsJolteon()))
			require.NoError(t, err)
			require.Equal(t, a, b)
		}
		var c FastHotStuffTC
		if rlp.DecodeBytes(data, &c) == nil {
			a, _ := rlp.EncodeToBytes(&c)
			b, err := rlp.EncodeToBytes(FastHotStuffTCOf(c.AsJolteon()))
			require.NoError(t, err)
			require.Equal(t, a, b)
			_ = c.MaxHighQCRound()
		}
	})
}
