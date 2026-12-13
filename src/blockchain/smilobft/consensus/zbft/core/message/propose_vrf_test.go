package message

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

func vrfFixture(t *testing.T) (*types.CommitteeMember, Signer, []byte, []byte, *types.Block) {
	seal, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	member := &types.CommitteeMember{Address: crypto.PubkeyToAddress(seal.PublicKey), ConsensusKey: bk.PublicKey(), ConsensusKeyBytes: bk.PublicKey().Marshal(), VotingPower: common.Big1, Index: 0}
	_, proof, err := vrf.Prove(seal, []byte("alpha"))
	require.NoError(t, err)
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3)})
	return member, func(h common.Hash) blst.Signature { return bk.Sign(h[:]) }, crypto.CompressPubkey(&seal.PublicKey), proof, block
}

// A proposal with the proof of the lottery goes through the wire with its proof, and the signature covers the proof.
func TestProposeVRFRoundTrip(t *testing.T) {
	member, signer, key, proof, block := vrfFixture(t)
	p := NewProposeVRF(1, 3, -1, block, signer, member, key, proof)
	require.True(t, p.HasVRF())
	got := &Propose{}
	require.NoError(t, rlp.Decode(bytes.NewReader(p.Payload()), got))
	require.Equal(t, key, got.VRFKey())
	require.Equal(t, proof, got.VRFProof())
	require.Equal(t, p.signatureInput, got.signatureInput)

	// a proof which is another changes what is signed
	_, _, _, _, _ = vrfFixture(t)
	otherKey, _ := crypto.GenerateKey()
	_, otherProof, _ := vrf.Prove(otherKey, []byte("beta"))
	q := NewProposeVRF(1, 3, -1, block, signer, member, key, otherProof)
	require.NotEqual(t, p.signatureInput, q.signatureInput, "the signature covers the proof")
	// and a proposal with no proof is signed as before the lottery existed
	plain := NewPropose(1, 3, -1, block, signer, member)
	require.False(t, plain.HasVRF())
	old, _ := rlp.EncodeToBytes([]interface{}{ProposalCode, uint64(1), uint64(3), uint64(0), true, block.Hash()})
	require.Equal(t, plain.signatureInput, hashOf(old), "no proof: the signature input is the one of the Tendermint proposal")
}

func hashOf(b []byte) common.Hash { return autcrypto.Hash(b) }

// Half a proof, a proof of the wrong size or a key of the wrong size is refused at decoding.
func TestProposeVRFSizes(t *testing.T) {
	member, signer, key, proof, block := vrfFixture(t)
	for name, tc := range map[string]struct{ key, proof []byte }{
		"key only":    {key, nil},
		"proof only":  {nil, proof},
		"short proof": {key, proof[:VRFProofSize-1]},
		"long proof":  {key, append(append([]byte{}, proof...), 0)},
		"short key":   {key[:VRFKeySize-1], proof},
	} {
		p := NewProposeVRF(1, 3, -1, block, signer, member, tc.key, tc.proof)
		require.Error(t, rlp.Decode(bytes.NewReader(p.Payload()), &Propose{}), name)
	}
	ok := NewProposeVRF(1, 3, -1, block, signer, member, key, proof)
	require.NoError(t, rlp.Decode(bytes.NewReader(ok.Payload()), &Propose{}))
}

// The proposals of a round: one per signer, the primary one is the first, SetPrimary moves it, and a proposal which was set unverified
// then verified is replaced.
func TestRoundMessagesLotteryProposals(t *testing.T) {
	member, signer, key, proof, _ := vrfFixture(t)
	member2, signer2, key2, proof2, _ := vrfFixture(t)
	member2.Index = 1
	b1 := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(1)})
	b2 := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(2)})
	b3 := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(3), Nonce: types.EncodeNonce(3)})
	p1 := NewProposeVRF(1, 3, -1, b1, signer, member, key, proof)
	p2 := NewProposeVRF(1, 3, -1, b2, signer2, member2, key2, proof2)
	dup := NewProposeVRF(1, 3, -1, b3, signer, member, key, proof) // the same signer, another block

	rm := NewRoundMessages()
	require.True(t, rm.AddProposal(p1, true))
	require.True(t, rm.AddProposal(p2, true))
	require.False(t, rm.AddProposal(dup, true), "one proposal per signer")
	require.Len(t, rm.Proposals(), 2)
	require.True(t, rm.HasProposalFrom(member.Address))
	require.False(t, rm.HasProposalFrom(common.Address{1}))
	require.Equal(t, b1.Hash(), rm.ProposalHash(), "the first one is the primary")
	require.True(t, rm.SetPrimary(b2.Hash()))
	require.Equal(t, b2.Hash(), rm.ProposalHash())
	require.False(t, rm.SetPrimary(common.Hash{9}), "no such proposal")
	require.Equal(t, b2.Hash(), rm.ProposalHash(), "the primary does not change")
	require.True(t, rm.IsProposalVerifiedFor(b1.Hash()))
	require.False(t, rm.IsProposalVerifiedFor(b3.Hash()))
	// a proposal with no checked output ranks last; a checked one before it
	require.Equal(t, [32]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, p1.Rank())
	p1.SetVRFOutput([]byte("some output"))
	r := p1.Rank()
	require.True(t, bytes.Compare(r[:], bytes.Repeat([]byte{0xff}, 32)) < 0)
}
