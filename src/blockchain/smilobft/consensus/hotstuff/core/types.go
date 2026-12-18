// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"fmt"
	"io"
	"math"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Engine interface {
	Start() error
	Stop() error

	// IsProposer tells whether this validator is the leader of the view it is in (safe to call from any goroutine).
	IsProposer() bool

	// IsCurrentProposal tells whether the hash is the one of the block of the miner for this height.
	IsCurrentProposal(blockHash common.Hash) bool
}

// State is how far this validator is in the view: what it voted.
type State uint64

const (
	StateAcceptRequest  State = iota // waiting for the PROPOSE of the leader
	StateVotedPrepare                // voted PREPARE for the block of the view
	StateVotedPreCommit              // holds the prepare QC, voted PRECOMMIT
	StateVotedCommit                 // holds the precommit QC (locked), voted COMMIT
	StateDecided                     // holds the commit QC: the block is final
)

func (s State) String() string {
	switch s {
	case StateAcceptRequest:
		return "Accept request"
	case StateVotedPrepare:
		return "Voted prepare"
	case StateVotedPreCommit:
		return "Voted precommit"
	case StateVotedCommit:
		return "Voted commit"
	case StateDecided:
		return "Decided"
	}
	return "Unknown"
}

// The codes of the messages.
const (
	msgPropose uint64 = iota // leader -> all: the block, with the prepare QC which justifies it after a view change
	msgVote                  // replica -> leader: a vote of a phase
	msgQC                    // leader -> all: the QC of a phase, which starts the next one (and DECIDE for the last)
	msgNewView               // replica -> leader of the next view: the prepare QC and its block
	msgTimeout               // replica -> all: this validator entered a view because of a timeout (view synchronisation)
)

// The phases of a view. A vote and a QC are of one phase: what is signed has the phase in it.
const (
	phasePrepare   uint64 = 1
	phasePreCommit uint64 = 2
	phaseCommit    uint64 = 3
)

func phaseName(p uint64) string {
	switch p {
	case phasePrepare:
		return "PREPARE"
	case phasePreCommit:
		return "PRECOMMIT"
	case phaseCommit:
		return "COMMIT"
	}
	return fmt.Sprintf("phase %d", p)
}

type message struct {
	Code          uint64
	Msg           []byte
	Address       common.Address
	Signature     []byte
	CommittedSeal []byte
}

// ==============================================
//
// define the functions that needs to be provided for rlp Encoder/Decoder.

// EncodeRLP serializes m into the Ethereum RLP format.
func (m *message) EncodeRLP(w io.Writer) error {
	return rlp.Encode(w, []interface{}{m.Code, m.Msg, m.Address, m.Signature, m.CommittedSeal})
}

// DecodeRLP implements rlp.Decoder, and load the consensus fields from a RLP stream.
func (m *message) DecodeRLP(s *rlp.Stream) error {
	var msg struct {
		Code          uint64
		Msg           []byte
		Address       common.Address
		Signature     []byte
		CommittedSeal []byte
	}

	if err := s.Decode(&msg); err != nil {
		return err
	}
	m.Code, m.Msg, m.Address, m.Signature, m.CommittedSeal = msg.Code, msg.Msg, msg.Address, msg.Signature, msg.CommittedSeal
	return nil
}

// ==============================================
//
// define the functions that needs to be provided for core.

func (m *message) FromPayload(b []byte, validateFn func([]byte, []byte) (common.Address, error)) error {
	// Decode message
	err := rlp.DecodeBytes(b, &m)
	if err != nil {
		log.Error("Istanbul, core/types.go, FromPayload, DecodeBytes, ", "err", err, "message", m)
		return err
	}

	// Validate message (on a message without Signature)
	if validateFn != nil {
		var payload []byte
		payload, err = m.PayloadNoSig()
		if err != nil {
			log.Error("Istanbul, core/types.go, FromPayload, PayloadNoSig, ", "err", err, "message", m)
			return err
		}

		// The signature has to be the claimed sender's, otherwise one validator
		// could vote in the name of another.
		var signer common.Address
		signer, err = validateFn(payload, m.Signature)
		if err == nil && signer != m.Address {
			err = istanbul.ErrUnauthorizedAddress
		}
		if err != nil {
			log.Error("Istanbul, core/types.go, FromPayload, validateFn", "err", err, "message", m)
		}
	}
	// Still return the message even the err is not nil
	return err
}

func (m *message) Payload() ([]byte, error) {
	return rlp.EncodeToBytes(m)
}

func (m *message) PayloadNoSig() ([]byte, error) {
	return rlp.EncodeToBytes(&message{
		Code:          m.Code,
		Msg:           m.Msg,
		Address:       m.Address,
		Signature:     []byte{},
		CommittedSeal: m.CommittedSeal,
	})
}

func (m *message) Decode(val interface{}) error {
	return rlp.DecodeBytes(m.Msg, val)
}

func (m *message) String() string {
	return fmt.Sprintf("{Code: %v, Address: %v}", m.Code, m.Address.String())
}

// ==============================================
//
// helper functions

func Encode(val interface{}) ([]byte, error) {
	return rlp.EncodeToBytes(val)
}

func rlpDecode(b []byte, v interface{}) error { return rlp.DecodeBytes(b, v) }

// maxView is the highest view: the view goes into the header as the round of the committed seals, a uint32.
const maxView = math.MaxUint32

// validView tells whether a view from the network has a height and a view which fit their types: a view which does not
// (2^64 + 3) would be counted as the view 3 by Uint64().
func validView(v *istanbul.View) bool {
	return v != nil && v.Round != nil && v.Sequence != nil && v.Round.Sign() >= 0 && v.Sequence.Sign() >= 0 &&
		v.Round.IsUint64() && v.Round.Uint64() <= maxView && v.Sequence.IsUint64()
}

// ==============================================
//
// the payloads

// qc is a quorum certificate: the signatures of a quorum of validators on the vote of a phase for a block in a view.
// The signers are not listed: they are recovered from the signatures, which are the bare 65 bytes (not messages).
type qc struct {
	Phase  uint64
	View   *istanbul.View
	Digest common.Hash
	// Sigs are the signatures of the validators; with BLS certificates one aggregate, and Signers says of whom
	Sigs    [][]byte
	Signers []byte `rlp:"optional"`
}

func (q *qc) valid() bool {
	return q != nil && (q.Phase >= phasePrepare && q.Phase <= phaseCommit) && validView(q.View)
}

// proposeMsg is the payload of a PROPOSE. After a view change it has the prepare QC of the block (the highest one the
// leader was told of): a replica which is locked on another block accepts the proposal only for a QC of a view above
// its lock.
type proposeMsg struct {
	View     *istanbul.View
	Proposal istanbul.Proposal
	Justify  []*qc // none, or one: a slice because RLP has no optional struct
}

func (p *proposeMsg) EncodeRLP(w io.Writer) error {
	j := p.Justify
	if j == nil {
		j = []*qc{}
	}
	return rlp.Encode(w, []interface{}{p.View, p.Proposal, j})
}

func (p *proposeMsg) DecodeRLP(s *rlp.Stream) error {
	var m struct {
		View     *istanbul.View
		Proposal *types.Block
		Justify  []*qc
	}
	if err := s.Decode(&m); err != nil {
		return err
	}
	if !validView(m.View) || m.Proposal == nil || len(m.Justify) > 1 {
		return errInvalidMessage
	}
	p.View, p.Proposal, p.Justify = m.View, m.Proposal, m.Justify
	return nil
}

// voteMsg is the payload of a VOTE. The signature of the vote is the CommittedSeal field of the envelope: the message
// signature authenticates the message, this one is what goes into the QC.
type voteMsg struct {
	Phase  uint64
	View   *istanbul.View
	Digest common.Hash
}

// qcMsg is the payload of a QC message of the leader.
type qcMsg struct {
	QC *qc
}

// newViewMsg is the payload of a NEW-VIEW: the view the validator goes to, and the block it holds the prepare QC of, with
// the QC (a QC has the hash only: the leader needs the block to propose it).
type newViewMsg struct {
	View   *istanbul.View
	HighQC []*qc
	Block  []byte // the RLP of the block of the QC, empty without QC
}

// timeoutMsg is the payload of a TIMEOUT: the view the validator entered.
type timeoutMsg struct {
	View *istanbul.View
}

func (n *newViewMsg) block() (*types.Block, error) {
	if len(n.Block) == 0 {
		return nil, nil
	}
	var b types.Block
	if err := rlp.DecodeBytes(n.Block, &b); err != nil {
		return nil, err
	}
	return &b, nil
}
