package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/private"
)

// downVault is what the verification of a block with a private transaction fails with while the node cannot reach its
// private transaction manager.
var downVault = fmt.Errorf("could not apply tx: %w", &private.UnreachableError{Hash: []byte{1}, Err: errors.New("connection refused")})

// The proposer has done nothing wrong: it is not jailed for the manager of this node being down.
func TestAProposerIsNotJailedForTheVaultOfTheNode(t *testing.T) {
	assert.False(t, shouldJailSigner(downVault))
	assert.True(t, shouldJailSigner(errors.New("invalid proposal")))
}

// The others may commit a block which this node cannot verify, as its manager is down. It does not take that for a
// quorum on an invalid block: the block comes to it by the import, which waits for the manager.
func TestAQuorumOnABlockWhichNeedsTheVault(t *testing.T) {
	e := NewConsensusEnv(t, func(e *ConsensusENV) {
		e.curRound = 1
		e.step = Propose
	})
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	backendMock := interfaces.NewMockBackend(ctrl)
	e.setupCore(backendMock, e.clientAddress)

	proposal := generateBlockProposal(0, e.curHeight, -1, false, signer(e, 0), member(e, 0), e.previousValue.Header())
	hash := proposal.Block().Hash()
	round := e.core.messages.GetOrCreate(0)
	for i := range e.committee.Committee().Members {
		m := &e.committee.Committee().Members[i]
		round.AddPrecommit(message.NewPrecommit(0, e.curHeight.Uint64(), hash, makeSigner(e.keys[m.Address].consensus), m, e.committeeSize))
	}

	backendMock.EXPECT().IsProposalStateCached(hash).Return(false)
	backendMock.EXPECT().VerifyProposal(proposal.Block()).Return(time.Duration(0), downVault)

	err := e.core.handleMsg(context.Background(), proposal)
	assert.True(t, errors.Is(err, constants.ErrOldRoundMessage), "%v", err)
	assert.Equal(t, Propose, e.core.step, "the node has not committed")
}
