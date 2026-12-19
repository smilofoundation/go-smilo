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
	"bytes"
	"fmt"
	"io"
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Engine interface {
	Start() error
	Stop() error

	IsProposer() bool

	// verify if a hash is the same as the proposed block in the current pending request
	//
	// this is useful when the engine is currently the proposer
	//
	// pending request is populated right at the preprepare stage so this would give us the earliest verification
	// to avoid any race condition of coming propagated blocks
	IsCurrentProposal(blockHash common.Hash) bool
}

type State uint64

const (
	StateAcceptRequest State = iota
	StatePreprepared
	StatePrepared
	StateCommitted
)

func (s State) String() string {
	if s == StateAcceptRequest {
		return "Accept request"
	} else if s == StatePreprepared {
		return "Preprepared"
	} else if s == StatePrepared {
		return "Prepared"
	} else if s == StateCommitted {
		return "Committed"
	} else {
		return "Unknown"
	}
}

// Cmp compares s and y and returns:
//
//	-1 if s is the previous state of y
//	 0 if s and y are the same state
//	+1 if s is the next state of y
func (s State) Cmp(y State) int {
	if uint64(s) < uint64(y) {
		return -1
	}
	if uint64(s) > uint64(y) {
		return 1
	}
	return 0
}

const (
	msgPreprepare uint64 = iota
	msgPrepare
	msgCommit
	msgRoundChange
	//msgAll
)

type message struct {
	Code          uint64
	Msg           []byte
	Address       common.Address
	Signature     []byte
	CommittedSeal []byte

	// What a ROUND-CHANGE of a validator which prepared a block brings with it, outside of what it signs: the block and
	// the signed PREPARE messages of a quorum. The signed payload names the block by its hash and the PREPARE messages
	// are signed by their senders, so neither needs the signature, and a PRE-PREPARE takes the ROUND-CHANGE messages of
	// its justification without them: one block and one proof, whatever the number of validators. A message between
	// validators is limited to 10 MiB.
	Block []byte
	Proof [][]byte
}

// ==============================================
//
// define the functions that needs to be provided for rlp Encoder/Decoder.

// EncodeRLP serializes m into the Ethereum RLP format.
func (m *message) EncodeRLP(w io.Writer) error {
	fields := []interface{}{m.Code, m.Msg, m.Address, m.Signature, m.CommittedSeal}
	if len(m.Block) > 0 || len(m.Proof) > 0 {
		fields = append(fields, m.Block, m.Proof)
	}
	return rlp.Encode(w, fields)
}

// DecodeRLP implements rlp.Decoder, and load the consensus fields from a RLP stream.
func (m *message) DecodeRLP(s *rlp.Stream) error {
	var msg struct {
		Code          uint64
		Msg           []byte
		Address       common.Address
		Signature     []byte
		CommittedSeal []byte
		Block         []byte   `rlp:"optional"`
		Proof         [][]byte `rlp:"optional"`
	}

	if err := s.Decode(&msg); err != nil {
		return err
	}
	m.Code, m.Msg, m.Address, m.Signature, m.CommittedSeal = msg.Code, msg.Msg, msg.Address, msg.Signature, msg.CommittedSeal
	m.Block, m.Proof = msg.Block, msg.Proof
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
	if err := m.shape(); err != nil {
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

// The most a proof can hold: a signed PREPARE is under 200 bytes. The number of validators of the height is checked
// when the proof is (checkPreparedProof), these bounds hold for a message which waits for its turn.
const (
	maxProofMessages = 4096
	maxProofEntry    = 256
)

// shape refuses a message with a part which its code has no use for. Nobody signs Block and Proof, and nobody reads the
// committed seal of a message which is no COMMIT: padded, they would travel on in proofs, queues and gossip, and a
// message which carries a padded PREPARE in its proof would pass the 10 MiB of a message.
func (m *message) shape() error {
	if m.Code != msgRoundChange && (len(m.Block) != 0 || len(m.Proof) != 0) {
		return errInvalidMessage
	}
	if len(m.Proof) > maxProofMessages {
		return errInvalidMessage
	}
	for _, p := range m.Proof {
		if len(p) == 0 || len(p) > maxProofEntry {
			return errInvalidMessage
		}
	}
	want := 0
	if m.Code == msgCommit {
		want = crypto.SignatureLength
	}
	if len(m.CommittedSeal) != want {
		return errInvalidMessage
	}
	return nil
}

// size is the number of bytes of the parts of the message which have no fixed size.
func (m *message) size() int {
	size := len(m.Msg) + len(m.Signature) + len(m.CommittedSeal) + len(m.Block)
	for _, p := range m.Proof {
		size += len(p) + 24 // the header of the slice: many short entries take memory too
	}
	return size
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

// ==============================================
//
// the payloads of the messages which QBFT adds to the ones of IBFT: a PREPARE and a COMMIT carry an istanbul.Subject
// as in IBFT.

// preprepareMsg is the payload of a PRE-PREPARE. Above round zero it carries the justification of the round: the signed
// ROUND-CHANGE messages (the full signed messages, as the validators sent them) of a quorum.
type preprepareMsg struct {
	View         *istanbul.View
	Proposal     istanbul.Proposal
	RoundChanges [][]byte
}

// EncodeRLP serializes the PRE-PREPARE payload.
func (p *preprepareMsg) EncodeRLP(w io.Writer) error {
	return rlp.Encode(w, []interface{}{p.View, p.Proposal, p.RoundChanges})
}

// DecodeRLP loads the PRE-PREPARE payload from a RLP stream.
func (p *preprepareMsg) DecodeRLP(s *rlp.Stream) error {
	var pp struct {
		View         *istanbul.View
		Proposal     *types.Block
		RoundChanges [][]byte
	}
	if err := s.Decode(&pp); err != nil {
		return err
	}
	if !validView(pp.View) || pp.Proposal == nil {
		return errInvalidMessage
	}
	p.View, p.Proposal, p.RoundChanges = pp.View, pp.Proposal, pp.RoundChanges
	return nil
}

// roundChangeMsg is the payload of a ROUND-CHANGE. A validator which prepared a block in an earlier round of the same
// height says in which round (PreparedRound) and which block, and proves it with the signed PREPARE messages of a quorum.
// The signed payload has the hash of the block (Digest); the block and the proof travel next to it (message.Block and
// message.Proof), and attach puts them into Proposal and Prepares.
type roundChangeMsg struct {
	View *istanbul.View
	// Prepared is false when the validator prepared nothing at this height: the other fields are empty.
	Prepared      bool
	PreparedRound *big.Int
	Digest        common.Hash
	Proposal      istanbul.Proposal // not in the signed payload
	Prepares      [][]byte          // not in the signed payload
}

// digest is the hash of the prepared block: the one which was signed, or that of the block which the message was made with.
func (r *roundChangeMsg) digest() common.Hash {
	if r.Proposal != nil {
		return r.Proposal.Hash()
	}
	return r.Digest
}

// message is the ROUND-CHANGE message of the payload, before the address and the signature: the signed part, and next to
// it the proof and the block, as its proposer made it (the seals and the round of its header emptied).
func (r *roundChangeMsg) message() (*message, error) {
	payload, err := Encode(r)
	if err != nil {
		return nil, err
	}
	m := &message{Code: msgRoundChange, Msg: payload}
	if r.Prepared {
		block, ok := r.Proposal.(*types.Block)
		if !ok {
			return nil, errInvalidMessage
		}
		clean, err := reproposal.Clean(block)
		if err != nil {
			return nil, err
		}
		if m.Block, err = rlp.EncodeToBytes(clean); err != nil {
			return nil, err
		}
		m.Proof = r.Prepares
	}
	return m, nil
}

// attach takes the block and the proof which came with the message. The block has to be the one which was signed, and as
// its proposer made it: the hash says nothing about the seals, the round and the body, so whoever sends the message along
// could otherwise change them, and the message would travel on in as many forms as anyone cared to make.
func (r *roundChangeMsg) attach(m *message) error {
	if !r.Prepared {
		if len(m.Block) != 0 || len(m.Proof) != 0 {
			return errInvalidMessage
		}
		return nil
	}
	var block types.Block
	if err := rlp.DecodeBytes(m.Block, &block); err != nil {
		return errInvalidMessage
	}
	if block.Hash() != r.Digest {
		return errInvalidJustification
	}
	clean, err := reproposal.Clean(&block)
	if err != nil {
		return errInvalidJustification
	}
	if data, err := rlp.EncodeToBytes(clean); err != nil || !bytes.Equal(data, m.Block) {
		return errInvalidJustification
	}
	r.Proposal, r.Prepares = clean, m.Proof
	return nil
}

// EncodeRLP serializes the signed ROUND-CHANGE payload.
func (r *roundChangeMsg) EncodeRLP(w io.Writer) error {
	var prepared uint64
	var round = new(big.Int)
	var digest common.Hash
	if r.Prepared {
		prepared, round, digest = 1, r.PreparedRound, r.digest()
	}
	return rlp.Encode(w, []interface{}{r.View, prepared, round, digest})
}

// DecodeRLP loads the ROUND-CHANGE payload from a RLP stream.
func (r *roundChangeMsg) DecodeRLP(s *rlp.Stream) error {
	var rc struct {
		View          *istanbul.View
		Prepared      uint64
		PreparedRound *big.Int
		Digest        common.Hash
	}
	if err := s.Decode(&rc); err != nil {
		return err
	}
	if !validView(rc.View) || rc.PreparedRound == nil || !rc.PreparedRound.IsUint64() || rc.PreparedRound.Uint64() > maxRound || rc.Prepared > 1 {
		return errInvalidMessage
	}
	r.View = rc.View
	r.Prepared, r.PreparedRound, r.Digest, r.Proposal, r.Prepares = false, new(big.Int), common.Hash{}, nil, nil
	if rc.Prepared == 1 {
		r.Prepared, r.PreparedRound, r.Digest = true, rc.PreparedRound, rc.Digest
	} else if rc.Digest != (common.Hash{}) || rc.PreparedRound.Sign() != 0 {
		return errInvalidMessage
	}
	return nil
}

func rlpDecode(b []byte, v interface{}) error { return rlp.DecodeBytes(b, v) }

// maxRound is the highest round: the round goes into the header as a uint32.
const maxRound = math.MaxUint32

// validView tells whether a view from the network has a height and a round which fit their types. A round which does
// not (2^64 + 3) would be counted as the round 3 by Uint64() and be taken for a message of that round.
func validView(v *istanbul.View) bool {
	return v != nil && v.Round != nil && v.Sequence != nil && v.Round.Sign() >= 0 && v.Sequence.Sign() >= 0 &&
		v.Round.IsUint64() && v.Round.Uint64() <= maxRound && v.Sequence.IsUint64()
}
