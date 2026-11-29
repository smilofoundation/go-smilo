package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul/validator"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// sealCheckingBackend verifies signatures the way the real backend does.
type sealCheckingBackend struct{ istanbul.Backend }

func (sealCheckingBackend) CheckSignature(data []byte, address common.Address, sig []byte) error {
	signer, err := types.GetSignatureAddress(data, sig)
	if err == nil && signer != address {
		err = istanbul.ErrUnauthorizedAddress
	}
	return err
}

// A commit is only counted with the sender's seal of the block: the seals are
// written into the block and other nodes reject a block with a bad one.
func TestHandleCommitChecksCommittedSeal(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)

	c := NewTestSystemWithBackend(4, 1).backends[0].engine.(*core)
	c.backend = sealCheckingBackend{c.backend}
	c.valSet = validator.NewSet([]common.Address{sender, {1}, {2}, {3}}, istanbul.RoundRobin)
	c.current = newTestRoundState(&istanbul.View{Round: big.NewInt(0), Sequence: big.NewInt(1)}, c.valSet)
	c.state = StatePrepared

	subject := c.current.Subject()
	encoded, err := Encode(subject)
	require.NoError(t, err)
	seal := func(digest common.Hash) []byte {
		signature, err := crypto.Sign(crypto.Keccak256(PrepareCommittedSeal(digest)), key)
		require.NoError(t, err)
		return signature
	}
	commit := func(committedSeal []byte) error {
		_, src := c.valSet.GetByAddress(sender)
		return c.handleCommit(&message{Code: msgCommit, Msg: encoded, Address: sender, CommittedSeal: committedSeal}, src)
	}

	// no seal (a relabelled PREPARE), garbage, and the seal of another block
	for _, bad := range [][]byte{nil, make([]byte, 65), seal(common.Hash{1})} {
		require.Equal(t, errInvalidCommittedSeal, commit(bad))
		require.Zero(t, c.current.Commits.Size())
	}

	require.NoError(t, commit(seal(subject.Digest)))
	require.Equal(t, 1, c.current.Commits.Size())
}
