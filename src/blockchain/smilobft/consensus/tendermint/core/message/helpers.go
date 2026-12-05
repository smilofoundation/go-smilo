package message

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"math/big"
	"testing"
)

func CreatePrevote(t *testing.T, proposalHash common.Hash, round int64, height *big.Int, member types.CommitteeMember) *Message {
	var preVote = Vote{
		Round:             round,
		Height:            height,
		ProposedBlockHash: proposalHash,
	}

	encodedVote, err := rlp.EncodeToBytes(&preVote)
	if err != nil {
		t.Fatalf("Expected nil, got %v", err)
		return nil
	}

	expectedMsg := &Message{
		Code:          consensus.MsgPrevote,
		Payload:       encodedVote,
		Address:       member.Address,
		CommittedSeal: []byte{},
		Signature:     []byte{0x1},
		ConsensusMsg:  ConsensusMsg(&preVote),
		Power:         member.VotingPower,
	}
	return expectedMsg
}
