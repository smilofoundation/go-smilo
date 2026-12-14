package rules

import (
	"encoding/binary"
	"errors"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// MaxProofSize is the most bytes of an encoded proof the node decodes (a proof carries consensus messages with aggregated signatures).
const MaxProofSize = 64 * 1024

// MaxEvidences is the most evidence messages of a proof the node accepts: the verifiers take at most a few of them; a quorum of prevotes is
// at most one message per distinct value, a few of them. It is much below the 1000 of the Autonity precompile.
const MaxEvidences = 64

var (
	ErrProofSize    = errors.New("proof is too large")
	ErrProofInvalid = errors.New("invalid proof")
)

// DecodeProof decodes the RLP of a proof, with the size and the evidence count bounded before the verifiers see it.
func DecodeProof(b []byte) (p *Proof, err error) {
	if len(b) == 0 || len(b) > MaxProofSize {
		return nil, ErrProofSize
	}
	defer func() {
		if r := recover(); r != nil {
			p, err = nil, ErrProofInvalid
		}
	}()
	p, err = decodeRawProof(b)
	if err != nil {
		return nil, err
	}
	if len(p.Evidences) > MaxEvidences {
		return nil, errMaxEvidences
	}
	return p, nil
}

// safe runs the check and turns a panic of a malformed message into a refusal: a panic in block processing must not be possible.
func safe(f func() bool) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
	}()
	return f()
}

// VerifyProofSignatures checks that the offender is a member of the committee and that the message and the evidence are signed by the
// members of that committee (the committee of the height of the message).
func VerifyProofSignatures(committee *types.Committee, p *Proof) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = ErrProofInvalid
		}
	}()
	if committee == nil || committee.Len() == 0 || p == nil || p.Message == nil {
		return ErrProofInvalid
	}
	if len(p.Evidences) > MaxEvidences {
		return errMaxEvidences
	}
	return verifyProofSignatures(committee, p)
}

// VerifyMisbehaviour says whether the proof (signatures already verified) proves the fault of its rule.
func VerifyMisbehaviour(p *Proof, committee *types.Committee) bool {
	return safe(func() bool { return misbehaviourVerifier{}.validateFault(p, committee) })
}

// VerifyAccusation says whether the accusation (signatures already verified) is well formed for its rule.
func VerifyAccusation(p *Proof, committee *types.Committee) bool {
	return safe(func() bool { return verifyAccusation(p, committee) })
}

// VerifyInnocence says whether the proof (signatures already verified) answers an accusation of its rule.
func VerifyInnocence(p *Proof, committee *types.Committee) bool {
	return safe(func() bool { return verifyInnocenceProof(p, committee) })
}

// PreVerifyAccusation is the check of the age of an accusation which does not need the signatures: at least delta blocks old, not older than
// the range (less the grace period and a quarter of it).
func PreVerifyAccusation(height, currentHeight, heightRange, delta, gracePeriod uint64) error {
	return preVerifyHeights(height, currentHeight, heightRange, delta, gracePeriod)
}

// EncodeProof encodes a proof.
func EncodeProof(p *Proof) ([]byte, error) { return rlp.EncodeToBytes(p) }

// Statement is what a key said in a message: the code, height, round and value of its vote (and the valid round of a proposal). An accusation
// is about a statement and an innocence proof answers it, whichever aggregate carries it: the aggregate which the accuser has is made by its
// own aggregator and is not the one the accused holds, so the hash of the message can not be what the two are matched by.
func Statement(m message.Msg) common.Hash {
	var b [1 + 8 + 8 + 32 + 8]byte
	b[0] = m.Code()
	binary.BigEndian.PutUint64(b[1:], m.H())
	binary.BigEndian.PutUint64(b[9:], uint64(m.R()))
	copy(b[17:], m.Value().Bytes())
	if lp, ok := m.(*message.LightProposal); ok {
		binary.BigEndian.PutUint64(b[49:], uint64(lp.ValidRound()))
	}
	return crypto.Keccak256Hash(b[:])
}
