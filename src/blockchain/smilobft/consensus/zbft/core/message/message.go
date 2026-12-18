// Package message implements an interface and the three underlying consensus messages types that
// tendermint is using: Propose, Prevote and Precommit.
// In addition to that, we have a special type, the "Light Proposal" which is being used for
// accountability purposes. Light proposals are never directly brodcasted
// over the network but always part of a proof object, defined in the accountability package.
// There are three ways that a consensus message can be instantiated:
//   - using a "New" constructor, e.g. NewPrevote :
//     The object is fully created, with signature and final payload already pre-computed. Ready for use.
//   - decoding a RLP-encoded message from the wire. Needs to pass a two step verification process.
//   - using a Fake constructor. Used in tests.
//
// Messages received from the wire needs to pass two verification steps before they can be trusted:
// - Preverification, which attaches some auxiliary data to the message, such as bls keys and power information.
// - Verification, which validates the actual BLS signature.
//
// The two flags `preverified` and `verified` provide information on the status of the message.
package message

import (
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"math/big"
	"sort"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/metrics"
	"github.com/ethereum/go-ethereum/rlp"
)

var (
	ErrBadSignature          = errors.New("bad signature")
	ErrUnauthorizedAddress   = errors.New("unauthorized address")
	ErrInvalidIndividualVote = errors.New("individual vote has 0 signature")
)

// Internal message codes used by tendermint consensus engine and its accountability module.
const (
	ProposalCode uint8 = iota
	PrevoteCode
	PrecommitCode
	LightProposalCode
)

// Message IDs used by the ACN p2p network layer to deliver raw messages of the upper layer.
const (
	ProposeNetworkMsg        uint64 = 0x11
	PrevoteNetworkMsg        uint64 = 0x12
	PrecommitNetworkMsg      uint64 = 0x13
	SyncNetworkMsg           uint64 = 0x14
	AccountabilityNetworkMsg uint64 = 0x15
	// RevealNetworkMsg carries the reveal of a member of the committee for the beacon (a node which is not in the committee relays it)
	RevealNetworkMsg uint64 = 0x16
)

// NetworkCodes maps msg code to its raw msg ID for msg relaying in ACN network.
var NetworkCodes = map[uint8]uint64{
	ProposalCode:  ProposeNetworkMsg,
	PrevoteCode:   PrevoteNetworkMsg,
	PrecommitCode: PrecommitNetworkMsg,
}

type Signer func(hash common.Hash) blst.Signature

// TODO: To save space we could send only the signer index instead of the signer address
type Propose struct {
	block      *types.Block
	validRound int64
	// node address of the signer, populated at decoding phase
	signer common.Address
	// populated at PreValidate phase
	signerIndex int      // index of the signer in the committee
	power       *big.Int // power of signer
	// the proof of the lottery of the proposer (consensus/zbft/core/lottery.go): the public key of the seal key of the member (33 bytes,
	// compressed) and the proof of its VRF; empty on a chain with no lottery. The output is known when the proof was checked.
	vrfKey    []byte
	vrfProof  []byte
	vrfOutput []byte
	base
}

// extPropose is the actual proposal object being exchanged on the network
// before RLP serialization.
type extPropose struct {
	Code            uint8
	Round           uint64
	Height          uint64
	ValidRound      uint64
	IsValidRoundNil bool
	ProposalBlock   *types.Block
	// since we do not have ecrecover with BLS signatures, we need to also send the signer in the message.
	// It is sent not-signed to facilitate aggregation.
	// If tampered with, the signature will fail anyways because we will fetch the wrong key.
	Signer    common.Address
	Signature *blst.BlsSignature
	// the lottery of the proposer, when the chain has one (covered by the signature)
	VRFKey   []byte `rlp:"optional"`
	VRFProof []byte `rlp:"optional"`
}

// Sizes of the proof of the lottery: a compressed key of secp256k1 and the proof of consensus/sport/vrf (gamma 33, c 16, s 32).
const (
	VRFKeySize   = 33
	VRFProofSize = 81
)

// proposalSignaturePayload is what the signature of a proposal covers: the lottery proof when it has one.
func proposalSignaturePayload(round uint64, height uint64, validRound uint64, isNil bool, block common.Hash, vrfKey, vrfProof []byte) []byte {
	items := []interface{}{ProposalCode, round, height, validRound, isNil, block}
	if len(vrfProof) > 0 {
		items = append(items, vrfKey, vrfProof)
	}
	out, _ := rlp.EncodeToBytes(items)
	return out
}

// ProposalSignatureInput is what the proposer signs for a proposal: the code, the round, the height, the valid round (and whether it is nil),
// the block and the proof of the lottery when there is one. The proof of an equivocation uses it.
func ProposalSignatureInput(round, height, validRound uint64, validRoundNil bool, block common.Hash, vrfKey, vrfProof []byte) common.Hash {
	return autcrypto.Hash(proposalSignaturePayload(round, height, validRound, validRoundNil, block, vrfKey, vrfProof))
}

// HasVRF says whether the proposal carries the proof of a lottery.
func (p *Propose) HasVRF() bool { return len(p.vrfProof) > 0 }

// VRFKey is the public key of the seal key which won the lottery, VRFProof the proof.
func (p *Propose) VRFKey() []byte   { return p.vrfKey }
func (p *Propose) VRFProof() []byte { return p.vrfProof }

// SetVRFOutput is called by the core when it has checked the proof: the output decides which of several proposals of a round is the
// best.
func (p *Propose) SetVRFOutput(out []byte) { p.vrfOutput = append([]byte(nil), out...) }

// Rank is the order of the proposals of a round: the smaller is the better one. A proposal with no checked output is the worst.
func (p *Propose) Rank() [32]byte {
	if len(p.vrfOutput) == 0 {
		var worst [32]byte
		for i := range worst {
			worst[i] = 0xff
		}
		return worst
	}
	var r [32]byte
	copy(r[:], autcrypto.Hash(p.vrfOutput).Bytes())
	return r
}

func (p *Propose) Code() uint8 {
	return ProposalCode
}

func (p *Propose) Block() *types.Block {
	return p.block
}

func (p *Propose) Power() *big.Int {
	if !p.preverified {
		panic("Trying to access power on not preverified proposal")
	}
	return p.power
}

func (p *Propose) ValidRound() int64 {
	return p.validRound
}
func (p *Propose) Value() common.Hash {
	return p.block.Hash()
}

func (p *Propose) String() string {
	return fmt.Sprintf("{code: %v, %s, ValidRound: %v, ProposedBlockHash: %v, signer: %v, power: %v}",
		p.Code(), p.base.String(), p.validRound, p.block.Hash().String(), p.signer, p.power)
}

func (p *Propose) ToLight() *LightProposal {
	return NewLightProposal(p)
}

func NewPropose(r int64, h uint64, vr int64, block *types.Block, signer Signer, self *types.CommitteeMember) *Propose {
	return NewProposeVRF(r, h, vr, block, signer, self, nil, nil)
}

// NewProposeVRF is a proposal with the proof of the lottery of its proposer.
func NewProposeVRF(r int64, h uint64, vr int64, block *types.Block, signer Signer, self *types.CommitteeMember, vrfKey, vrfProof []byte) *Propose {
	isValidRoundNil := false
	validRound := uint64(0)
	if vr == -1 {
		isValidRoundNil = true
	} else {
		validRound = uint64(vr)
	}

	// Calculate signature first
	signaturePayload := proposalSignaturePayload(uint64(r), h, validRound, isValidRoundNil, block.Hash(), vrfKey, vrfProof)
	signatureInput := autcrypto.Hash(signaturePayload)
	signature := signer(signatureInput)

	validator := self.Address

	payload, _ := rlp.EncodeToBytes(&extPropose{
		Code:            ProposalCode,
		Round:           uint64(r),
		Height:          h,
		ValidRound:      validRound,
		IsValidRoundNil: isValidRoundNil,
		ProposalBlock:   block,
		Signer:          validator,
		Signature:       signature.(*blst.BlsSignature),
		VRFKey:          vrfKey,
		VRFProof:        vrfProof,
	})

	return &Propose{
		block:       block,
		validRound:  vr,
		signer:      validator,
		signerIndex: int(self.Index),
		power:       self.VotingPower,
		vrfKey:      vrfKey,
		vrfProof:    vrfProof,
		base: base{
			height:         h,
			round:          r,
			signatureInput: signatureInput,
			signature:      signature,
			payload:        payload,
			hash:           autcrypto.Hash(payload),
			verified:       true,
			preverified:    true,
			signerKey:      self.ConsensusKey,
		},
	}
}

func (p *Propose) DecodeRLP(s *rlp.Stream) error {
	payload, err := s.Raw()
	if err != nil {
		return err
	}
	ext := &extPropose{}
	if err := rlp.DecodeBytes(payload, ext); err != nil {
		return err
	}
	if ext.Code != ProposalCode {
		return constants.ErrInvalidMessage
	}
	if ext.ProposalBlock == nil {
		return constants.ErrInvalidMessage
	}
	if ext.Signature == nil {
		return constants.ErrInvalidMessage
	}
	// proposals are signed by only one validator, signature cannot be 0
	if ext.Signature.IsZero() {
		return constants.ErrInvalidMessage
	}
	if ext.Round > constants.MaxRound || ext.ValidRound > constants.MaxRound {
		return constants.ErrInvalidMessage
	}
	if ext.Height == 0 {
		return constants.ErrInvalidMessage
	}
	if ext.Height != ext.ProposalBlock.NumberU64() {
		return constants.ErrInvalidMessage
	}
	// quorum certificate and commit round of a proposal should always be set to the default value
	if ext.ProposalBlock.HasCommitInformation() {
		return constants.ErrInvalidMessage
	}
	// the signature is over the hash of the block, which says nothing about its body
	if reproposal.CheckBody(ext.ProposalBlock) != nil {
		return constants.ErrInvalidMessage
	}
	// the proof of the lottery: both or none, of the right size; and not present and empty (the same signed proposal with another hash,
	// and a light proposal of it which a node refuses)
	if (ext.VRFKey != nil && len(ext.VRFKey) == 0) || (ext.VRFProof != nil && len(ext.VRFProof) == 0) {
		return constants.ErrInvalidMessage
	}
	if (len(ext.VRFKey) != 0 || len(ext.VRFProof) != 0) && (len(ext.VRFKey) != VRFKeySize || len(ext.VRFProof) != VRFProofSize) {
		return constants.ErrInvalidMessage
	}
	if ext.IsValidRoundNil {
		if ext.ValidRound != 0 {
			return constants.ErrInvalidMessage
		}
		p.validRound = -1
	} else {
		if ext.ValidRound >= ext.Round {
			return constants.ErrInvalidMessage
		}
		p.validRound = int64(ext.ValidRound)
	}

	p.round = int64(ext.Round)
	p.height = ext.Height
	p.block = ext.ProposalBlock
	p.signer = ext.Signer
	p.signature = ext.Signature
	p.payload = payload
	p.vrfKey, p.vrfProof, p.vrfOutput = ext.VRFKey, ext.VRFProof, nil
	// precompute hash and signature hash
	signaturePayload := proposalSignaturePayload(ext.Round, ext.Height, ext.ValidRound, ext.IsValidRoundNil, p.block.Hash(), ext.VRFKey, ext.VRFProof)
	p.signatureInput = autcrypto.Hash(signaturePayload)
	p.hash = autcrypto.Hash(payload)
	p.verified = false
	p.preverified = false
	return nil
}

func (p *Propose) Signer() common.Address {
	return p.signer
}

func (p *Propose) SignerIndex() int {
	if !p.preverified {
		panic("Trying to access signer index on not preverified proposal")
	}
	return p.signerIndex
}

func (p *Propose) PreValidate(committee *types.Committee, _ bool) error {
	if p.preverified {
		return nil
	}

	validator := committee.MemberByAddress(p.signer)
	if validator == nil {
		return ErrUnauthorizedAddress
	}

	p.signerKey = validator.ConsensusKey
	p.signerIndex = int(validator.Index)
	p.power = validator.VotingPower
	p.preverified = true
	return nil
}

type LightProposal struct {
	blockHash  common.Hash
	validRound int64
	// node address of the signer, populated at decoding phase
	signer common.Address
	// populated at PreValidate phase
	signerIndex int      // index of the signer in the committee
	power       *big.Int // power of signer
	base
}

type extLightProposal struct {
	Code            uint8
	Round           uint64
	Height          uint64
	ValidRound      uint64
	IsValidRoundNil bool
	ProposalBlock   common.Hash
	Signer          common.Address
	Signature       *blst.BlsSignature
	// the proof of the lottery, when the proposal has one: the proposer signed it with the rest, so a light proposal which lost it can not
	// be verified (a proof of the accountability carries light proposals). Optional: the proposals of a chain without a lottery keep their
	// bytes and their hash.
	VRFKey   []byte `rlp:"optional"`
	VRFProof []byte `rlp:"optional"`
}

func (p *LightProposal) Code() uint8 {
	return LightProposalCode
}

func (p *LightProposal) ValidRound() int64 {
	return p.validRound
}

func (p *LightProposal) Value() common.Hash {
	return p.blockHash
}

func (p *LightProposal) Power() *big.Int {
	return p.power
}

func (p *LightProposal) String() string {
	return fmt.Sprintf("{code: %v, %s, ValidRound: %v, BlockHash: %v, signer: %v, power: %v}", p.Code(), p.base.String(), p.validRound, p.blockHash, p.signer, p.power)
}

func NewLightProposal(proposal *Propose) *LightProposal {
	if !proposal.verified || !proposal.preverified {
		//temporary panic to catch bugs.
		panic("unverified light-proposal creation")
	}
	isValidRoundNil := false
	validRound := uint64(0)
	if proposal.validRound == -1 {
		isValidRoundNil = true
	} else {
		validRound = uint64(proposal.validRound)
	}
	payload, _ := rlp.EncodeToBytes(extLightProposal{
		Code:            LightProposalCode,
		Round:           uint64(proposal.round),
		Height:          proposal.height,
		ValidRound:      validRound,
		IsValidRoundNil: isValidRoundNil,
		ProposalBlock:   proposal.block.Hash(),
		Signer:          proposal.signer,
		Signature:       proposal.signature.(*blst.BlsSignature),
		VRFKey:          nilIfEmpty(proposal.vrfKey),
		VRFProof:        nilIfEmpty(proposal.vrfProof),
	})
	return &LightProposal{
		blockHash:   proposal.Block().Hash(),
		validRound:  proposal.validRound,
		signer:      proposal.signer,
		signerIndex: proposal.signerIndex,
		power:       proposal.power,
		base: base{
			round:          proposal.round,
			height:         proposal.height,
			signature:      proposal.signature,
			signatureInput: proposal.signatureInput,
			payload:        payload,
			hash:           autcrypto.Hash(payload),
			verified:       true,
			preverified:    true,
			signerKey:      proposal.signerKey,
		},
	}
}

func (p *LightProposal) DecodeRLP(s *rlp.Stream) error {
	payload, err := s.Raw()
	if err != nil {
		return err
	}
	ext := &extLightProposal{}
	if err := rlp.DecodeBytes(payload, ext); err != nil {
		return err
	}
	if ext.Code != LightProposalCode {
		return constants.ErrInvalidMessage
	}
	if ext.ProposalBlock == (common.Hash{}) {
		return constants.ErrInvalidMessage
	}
	if ext.Signature == nil {
		return constants.ErrInvalidMessage
	}
	// proposals are signed by only one validator, signature cannot be 0
	if ext.Signature.IsZero() {
		return constants.ErrInvalidMessage
	}
	if ext.Round > constants.MaxRound || ext.ValidRound > constants.MaxRound {
		return constants.ErrInvalidMessage
	}
	if ext.Height == 0 {
		return constants.ErrInvalidMessage
	}
	// one encoding for one proposal: the optional fields are left out when empty, so a copy with empty ones at its end (the same signed
	// proposal with another hash) is refused: an accusation is matched by hashes
	if (ext.VRFKey != nil && len(ext.VRFKey) == 0) || (ext.VRFProof != nil && len(ext.VRFProof) == 0) {
		return constants.ErrInvalidMessage
	}
	// the proof of the lottery: both or none, of the right size
	if (len(ext.VRFKey) != 0 || len(ext.VRFProof) != 0) && (len(ext.VRFKey) != VRFKeySize || len(ext.VRFProof) != VRFProofSize) {
		return constants.ErrInvalidMessage
	}
	if ext.IsValidRoundNil {
		if ext.ValidRound != 0 {
			return constants.ErrInvalidMessage
		}
		p.validRound = -1
	} else {
		if ext.ValidRound >= ext.Round {
			return constants.ErrInvalidMessage
		}
		p.validRound = int64(ext.ValidRound)
	}
	p.round = int64(ext.Round)
	p.height = ext.Height
	p.blockHash = ext.ProposalBlock
	p.signer = ext.Signer
	p.signature = ext.Signature
	p.payload = payload
	// precompute hash and signature hash
	p.signatureInput = autcrypto.Hash(proposalSignaturePayload(ext.Round, ext.Height, ext.ValidRound, ext.IsValidRoundNil, p.blockHash, ext.VRFKey, ext.VRFProof))
	p.hash = autcrypto.Hash(payload)
	p.verified = false
	p.preverified = false
	return nil
}

func (p *LightProposal) Signer() common.Address {
	return p.signer
}

func (p *LightProposal) SignerIndex() int {
	return p.signerIndex
}

func (p *LightProposal) PreValidate(committee *types.Committee, _ bool) error {
	if p.preverified {
		return nil
	}

	validator := committee.MemberByAddress(p.signer)
	if validator == nil {
		return ErrUnauthorizedAddress
	}

	p.signerKey = validator.ConsensusKey
	p.signerIndex = int(validator.Index)
	p.power = validator.VotingPower
	p.preverified = true
	return nil
}

// extVote is object being transmitted over the network to carry votes.
type extVote struct {
	// Code is redundant with the p2p.msg code however it is required
	// because we don't want to re-serialize the message again in order
	// to compute the hash value.
	Code      uint8
	Round     uint64
	Height    uint64
	Value     common.Hash
	Signers   *types.Signers
	Signature *blst.BlsSignature
}

// TODO: would be good to do the same thing for proposal and lightproposal (to avoid code repetition)
type vote struct {
	signers *types.Signers
	base
}

func (v *vote) Signers() *types.Signers {
	return v.signers
}

func (v *vote) Power() *big.Int {
	return v.signers.Power()
}

var maxCoefficientBg = bufferedGauge{} // Autonity's instant gauge: a no-op here

func (v *vote) PreValidate(committee *types.Committee, shouldRespectCap bool) error {
	if v.preverified {
		return nil
	}

	if err := v.signers.Validate(committee.Len()); err != nil {
		return fmt.Errorf("invalid signers information: %w", err)
	}

	// if it is an individual signature, it cannot be 0
	if v.signers.Len() == 1 && v.signature.IsZero() {
		return ErrInvalidIndividualVote
	}

	// compute aggregated key and auxiliary data structures
	keys := make([]blst.PublicKey, 0, v.signers.Len())
	powers := make(map[int]*big.Int)
	power := new(big.Int)

	v.signers.ForEachDistinctSigner(func(signerIndex int) {
		member := committee.Members[signerIndex]
		keys = append(keys, member.ConsensusKey)
		powers[signerIndex] = member.VotingPower
		power.Add(power, member.VotingPower)
	})

	maxCoefficient := v.signers.MaxCoefficient()
	if shouldRespectCap && maxCoefficient.BitLen() > cmn.VoteCap {
		return types.ErrInvalidCoefficient
	}

	if metrics.Enabled() {
		maxCoefficientBg.Add(maxCoefficient.Int64())
	}
	v.signers.AssignPower(powers, power)
	v.signerKey = v.signers.AggregatePublicKey(keys)
	v.preverified = true
	return nil
}

func (v *vote) String() string {
	return fmt.Sprintf("%s, signers: {%s}",
		v.base.String(), v.signers.String())
}

type Prevote struct {
	value common.Hash
	vote
}

func (p *Prevote) Code() uint8 {
	return PrevoteCode
}

func (p *Prevote) Value() common.Hash {
	return p.value
}

func (p *Prevote) String() string {
	return fmt.Sprintf("{code: %v, %s, value: %v}",
		p.Code(), p.vote.String(), p.value)
}

type Precommit struct {
	value common.Hash
	vote
}

func (p *Precommit) Code() uint8 {
	return PrecommitCode
}

func (p *Precommit) Value() common.Hash {
	return p.value
}

func (p *Precommit) String() string {
	return fmt.Sprintf("{code: %v, %s, value: %v}",
		p.Code(), p.vote.String(), p.value)
}

// newVote builds the vote of the local validator. (Upstream types it with generics, newVote[E Prevote | Precommit];
// here it gives the value and the vote and the callers wrap them.)
func newVote(code uint8, r int64, h uint64, value common.Hash, signer Signer, self *types.CommitteeMember, csize int) vote {
	// Pay attention that we're adding the message Code to the signature input data.
	signaturePayload, _ := rlp.EncodeToBytes([]interface{}{code, uint64(r), h, value})
	signatureInput := autcrypto.Hash(signaturePayload)
	signature := signer(signatureInput)

	signers := types.NewSigners(csize)
	signers.AddSigner(self)

	payload, _ := rlp.EncodeToBytes(extVote{
		Code:      code,
		Round:     uint64(r), // #nosec
		Height:    h,
		Value:     value,
		Signers:   signers,
		Signature: signature.(*blst.BlsSignature),
	})
	return vote{
		signers: signers,
		base: base{
			round:          r,
			height:         h,
			signature:      signature,
			payload:        payload,
			hash:           autcrypto.Hash(payload),
			signatureInput: signatureInput,
			verified:       true,
			preverified:    true,
			signerKey:      self.ConsensusKey,
		},
	}
}

func NewPrevote(r int64, h uint64, value common.Hash, signer Signer, self *types.CommitteeMember, csize int) *Prevote {
	return &Prevote{value: value, vote: newVote(PrevoteCode, r, h, value, signer, self, csize)}
}

func NewPrecommit(r int64, h uint64, value common.Hash, signer Signer, self *types.CommitteeMember, csize int) *Precommit {
	return &Precommit{value: value, vote: newVote(PrecommitCode, r, h, value, signer, self, csize)}
}

// NOTE: this function assumes that:
// 1. all votes are for the same signature input (code,h,r,value)
// 2. all votes have previously been preverified and cryptographically verified
func AggregatePrevotes(votes []Vote) []*Prevote {
	value, aggregates := aggregateVotes(votes, false)
	prevotes := make([]*Prevote, len(aggregates))
	for i := range aggregates {
		prevotes[i] = &Prevote{value: value, vote: aggregates[i]}
	}
	return prevotes
}

// NOTE: this function assumes that:
// 1. all votes are for the same signature input (code,h,r,value)
// 2. all votes have previously been preverified and cryptographically verified
func AggregatePrecommits(votes []Vote) []*Precommit {
	value, aggregates := aggregateVotes(votes, false)
	precommits := make([]*Precommit, len(aggregates))
	for i := range aggregates {
		precommits[i] = &Precommit{value: value, vote: aggregates[i]}
	}
	return precommits
}

func AggregatePrevotesSingle(votes []Vote) *Prevote {
	value, aggregates := aggregateVotes(votes, true)
	if len(aggregates) != 1 {
		panic(fmt.Sprintf("aggregation without boundary checking produced %d votes instead of 1", len(aggregates)))
	}
	return &Prevote{value: value, vote: aggregates[0]}
}

func AggregatePrecommitsSingle(votes []Vote) *Precommit {
	value, aggregates := aggregateVotes(votes, true)
	if len(aggregates) != 1 {
		panic(fmt.Sprintf("aggregation without boundary checking produced %d votes instead of 1", len(aggregates)))
	}
	return &Precommit{value: value, vote: aggregates[0]}
}

var (
	votesIn  = metrics.GetOrRegisterCounter("aggregator/votesin", nil)
	votesOut = metrics.GetOrRegisterCounter("aggregator/votesout", nil)
)

// NOTE: this function assumes that:
// 1. all votes are for the same signature input (code,h,r,value)
// 2. all votes have previously been cryptographically verified
//
// Upstream types it with generics (AggregateVotes[E Prevote | Precommit]); go-smilo's language level has none, so the
// votes are built here and the callers wrap them in the type they want.
func aggregateVotes(votes []Vote, ignoreBoundaries bool) (common.Hash, []vote) {
	// length safety checks
	if len(votes) == 0 {
		panic("Trying to aggregate empty set of votes")
	}

	code := votes[0].Code()

	csize := votes[0].Signers().CommitteeSize()

	skip := make([]bool, len(votes))
	var signersList []*types.Signers      //nolint
	var signaturesList [][]blst.Signature //nolint
	var publicKeysList [][]blst.PublicKey //nolint

	// order votes by decreasing number of distinct signers.
	// This ensures that we reduce as much as possible the number of duplicated signatures for the same validator
	sort.Slice(votes, func(i, j int) bool {
		return votes[i].Signers().Len() > votes[j].Signers().Len()
	})

	//TODO: I think we can have a more optimized version
	for i, vote := range votes {
		if skip[i] {
			continue
		}
		signers := types.NewSigners(csize)
		signers.Merge(vote.Signers())
		signatures := []blst.Signature{vote.Signature()}
		publicKeys := []blst.PublicKey{vote.SignerKey()}
		for j := i + 1; j < len(votes); j++ {
			if skip[j] {
				continue
			}
			other := votes[j]
			if !signers.AddsInformation(other.Signers()) {
				// this vote could potentially still aggregate with other votes.
				// however we don't care much since its signers are a subset of another vote.
				skip[j] = true
				continue
			}
			if !ignoreBoundaries && !signers.RespectsBoundaries(other.Signers()) {
				continue
			}
			signers.Merge(other.Signers())
			signatures = append(signatures, other.Signature())
			publicKeys = append(publicKeys, other.SignerKey())
			skip[j] = true
		}
		signersList = append(signersList, signers)
		signaturesList = append(signaturesList, signatures)
		publicKeysList = append(publicKeysList, publicKeys)
	}

	// build aggregates
	representative := votes[0]
	h := representative.H()
	r := representative.R()
	value := representative.Value()
	signatureInput := representative.SignatureInput()

	n := len(signersList)
	aggregates := make([]vote, n)
	for i := 0; i < n; i++ {
		var aggregatedSignature blst.Signature
		var aggregatedPublicKey blst.PublicKey
		var err error
		if len(signaturesList[i]) == 1 {
			aggregatedSignature = signaturesList[i][0]
			aggregatedPublicKey = publicKeysList[i][0]
		} else {
			aggregatedSignature = blst.AggregateSignatures(signaturesList[i])
			aggregatedPublicKey, err = blst.AggregatePublicKeys(publicKeysList[i])
			if err != nil {
				panic("Cannot generate aggregate public key from valid votes: " + err.Error()) //nolint
			}
		}

		payload, _ := rlp.EncodeToBytes(extVote{
			Code:      code,
			Round:     uint64(r), // #nosec
			Height:    h,
			Value:     value,
			Signers:   signersList[i],
			Signature: aggregatedSignature.(*blst.BlsSignature),
		})

		aggregates[i] = vote{
			signers: signersList[i],
			base: base{
				height:         h,
				round:          r,
				signatureInput: signatureInput,
				signature:      aggregatedSignature,
				payload:        payload,
				hash:           autcrypto.Hash(payload),
				verified:       true, // verified due to all votes being verified
				preverified:    true,
				signerKey:      aggregatedPublicKey, // this is not strictly necessary since the vote is already verified
			},
		}
	}
	// aggregation metrics
	if metrics.Enabled() {
		votesIn.Inc(int64(len(votes)))
		votesOut.Inc(int64(len(aggregates)))
	}

	return value, aggregates
}

func (p *Prevote) DecodeRLP(s *rlp.Stream) error {
	payload, err := s.Raw()
	if err != nil {
		return err
	}

	encoded := &extVote{}
	if err := rlp.DecodeBytes(payload, encoded); err != nil {
		return err
	}
	if encoded.Code != PrevoteCode {
		return constants.ErrInvalidMessage
	}
	if encoded.Signature == nil {
		return constants.ErrInvalidMessage
	}
	if encoded.Height == 0 {
		return constants.ErrInvalidMessage
	}
	if encoded.Round > constants.MaxRound {
		return constants.ErrInvalidMessage
	}
	if encoded.Signers == nil || encoded.Signers.Bitmap == nil || encoded.Signers.Coefficients == nil {
		return constants.ErrInvalidMessage
	}
	if encoded.Signers.SanityCheck() != nil {
		return constants.ErrInvalidMessage
	}
	p.height = encoded.Height
	p.round = int64(encoded.Round)
	p.value = encoded.Value
	p.signature = encoded.Signature
	p.signers = encoded.Signers
	p.payload = payload
	// precompute hash and signature hash
	p.signatureInput = VoteSignatureInput(encoded.Height, encoded.Round, PrevoteCode, encoded.Value)
	p.hash = autcrypto.Hash(payload)
	p.verified = false
	p.preverified = false
	return nil
}

func (p *Precommit) DecodeRLP(s *rlp.Stream) error {
	payload, err := s.Raw()
	if err != nil {
		return err
	}
	encoded := &extVote{}
	if err := rlp.DecodeBytes(payload, encoded); err != nil {
		return err
	}
	if encoded.Code != PrecommitCode {
		return constants.ErrInvalidMessage
	}
	if encoded.Signature == nil {
		return constants.ErrInvalidMessage
	}
	if encoded.Height == 0 {
		return constants.ErrInvalidMessage
	}
	if encoded.Round > constants.MaxRound {
		return constants.ErrInvalidMessage
	}
	if encoded.Signers == nil || encoded.Signers.Bitmap == nil || encoded.Signers.Coefficients == nil {
		return constants.ErrInvalidMessage
	}
	if encoded.Signers.SanityCheck() != nil {
		return constants.ErrInvalidMessage
	}
	p.height = encoded.Height
	p.round = int64(encoded.Round)
	p.value = encoded.Value
	p.signature = encoded.Signature
	p.signers = encoded.Signers
	p.payload = payload
	// precompute hash and signature hash
	p.signatureInput = VoteSignatureInput(encoded.Height, encoded.Round, PrecommitCode, encoded.Value)
	p.hash = autcrypto.Hash(payload)
	p.verified = false
	p.preverified = false
	return nil
}

func VoteSignatureInput(h uint64, r uint64, code uint8, v common.Hash) common.Hash {
	signaturePayload, _ := rlp.EncodeToBytes([]interface{}{code, r, h, v})
	return autcrypto.Hash(signaturePayload)
}

// PrepareCommittedSeal returns the input data to compute the committed seal for a given block hash.
func PrepareCommittedSeal(hash common.Hash, round int64, height *big.Int) common.Hash {
	// this is matching the signature input that we get from the committed messages.
	buf, _ := rlp.EncodeToBytes([]interface{}{PrecommitCode, uint64(round), height.Uint64(), hash})
	return autcrypto.Hash(buf)
}

// computes the power of a set of messages. Every sender's power is counted only once
func Power(messages []Msg) *big.Int {
	power := NewAggregatedPower()

	for _, msg := range messages {
		switch m := msg.(type) {
		case *Propose:
			power.Set(m.SignerIndex(), m.Power())
		case *Prevote, *Precommit:
			vote := m.(Vote)
			for index, signerPower := range vote.Signers().Powers() {
				power.Set(index, signerPower)
			}
		default:
			panic("unknown message type")
		}
	}
	return power.Power()
}

// OverQuorumVotes compute voting power out from a set of prevotes or precommits of a certain round and height, the caller
// should make sure that the votes belong to a certain round and height, it returns a set of votes that the corresponding
// voting power is over quorum, otherwise it returns nil.
func OverQuorumVotes(msgs []Msg, quorum *big.Int) (overQuorumVotes []Msg) {
	if Power(msgs).Cmp(quorum) >= 0 {
		return msgs
	}
	return nil
}

type Fake struct {
	FakeCode           uint8
	FakeRound          uint64
	FakeHeight         uint64
	FakeValue          common.Hash
	FakePayload        []byte
	FakeHash           common.Hash
	FakeSigners        *types.Signers
	FakeSignature      blst.Signature
	FakeSignatureInput common.Hash
	FakeSignerKey      blst.PublicKey

	// used only for proposal
	FakeBlock         *types.Block
	FakeValidRound    uint64
	FakeValidRoundNil bool
	FakeSigner        common.Address
	FakeSignerIndex   uint64
	FakePower         *big.Int
	FakeVerified      bool // for prevote and precommits this is set to true by default for now
}

func (f Fake) Code() uint8                                  { return f.FakeCode }
func (f Fake) R() int64                                     { return int64(f.FakeRound) } //nolint:gosec
func (f Fake) H() uint64                                    { return f.FakeHeight }
func (f Fake) Value() common.Hash                           { return f.FakeValue }
func (f Fake) Power() *big.Int                              { return f.FakePower }
func (f Fake) String() string                               { return "{fake}" }
func (f Fake) Hash() common.Hash                            { return f.FakeHash }
func (f Fake) Payload() []byte                              { return f.FakePayload }
func (f Fake) Signature() blst.Signature                    { return f.FakeSignature }
func (f Fake) PreValidate(_ *types.Committee, _ bool) error { return nil }
func (f Fake) Validate() error                              { return nil }
func (f Fake) SignatureInput() common.Hash                  { return f.FakeSignatureInput }
func (f Fake) SignerKey() blst.PublicKey                    { return f.FakeSignerKey }
func (f Fake) Verified() bool                               { return true }
func (f Fake) PreVerified() bool                            { return true }

func NewFakePropose(f Fake) *Propose {
	var vr int64
	if f.FakeValidRoundNil {
		vr = -1
	} else {
		vr = int64(f.FakeValidRound)
	}
	return &Propose{
		block:       f.FakeBlock,
		validRound:  vr,
		signer:      f.FakeSigner,
		signerIndex: int(f.FakeSignerIndex),
		power:       f.FakePower,
		base: base{
			round:          int64(f.FakeRound),
			height:         f.FakeHeight,
			signatureInput: f.FakeSignatureInput,
			signature:      f.FakeSignature,
			payload:        f.FakePayload,
			hash:           f.FakeHash,
			signerKey:      f.FakeSignerKey,
			preverified:    true,
			verified:       f.FakeVerified,
		},
	}
}

func NewFakePrevote(f Fake) *Prevote {
	return &Prevote{
		value: f.FakeValue,
		vote: vote{
			signers: f.FakeSigners,
			base: base{
				round:          int64(f.FakeRound),
				height:         f.FakeHeight,
				signatureInput: f.FakeSignatureInput,
				signature:      f.FakeSignature,
				payload:        f.FakePayload,
				hash:           f.FakeHash,
				signerKey:      f.FakeSignerKey,
				preverified:    true,
				verified:       true,
			},
		},
	}
}

func NewFakePrecommit(f Fake) *Precommit {
	return &Precommit{
		value: f.FakeValue,
		vote: vote{
			signers: f.FakeSigners,
			base: base{
				round:          int64(f.FakeRound),
				height:         f.FakeHeight,
				signatureInput: f.FakeSignatureInput,
				signature:      f.FakeSignature,
				payload:        f.FakePayload,
				hash:           f.FakeHash,
				signerKey:      f.FakeSignerKey,
				preverified:    true,
				verified:       true,
			},
		},
	}
}

// bufferedGauge is the instant metric of Autonity (metrics.BufferedGauge), which go-smilo's metrics package does not
// have: nothing is kept.
type bufferedGauge struct{}

// Add records a value (nothing here).
func (bufferedGauge) Add(int64) {}

// nilIfEmpty is a nil slice for an empty one: an optional field which is empty is left out of the encoding.
func nilIfEmpty(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}
