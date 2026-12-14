package faults

import (
	"crypto/ecdsa"
	"math/big"
	"math/rand"

	engineCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
)

// The helpers of the tests, copied from the former copy of the Autonity accountability in this tree (fault_detector_test.go, removed with this change) and consensus/zbft/rules (helpers_test.go): a
// committee of 5 members with BLS keys, and constructors of signed messages.

var (
	committee, keys, _ = generateCommittee()
	cSize              = committee.Len()
	proposerIdx        = 0
	prevoterIdx        = 2
	proposerKey        = keys[proposerIdx]
	signer             = makeSigner(proposerKey)
	self               = &committee.Members[proposerIdx]
)

func generateCommittee() (*types.Committee, []blst.SecretKey, []*ecdsa.PrivateKey) {
	n := 5
	c := new(types.Committee)
	pkeys := make([]*ecdsa.PrivateKey, n)
	consensusKeys := make([]blst.SecretKey, n)
	for i := 0; i < n; i++ {
		privateKey, _ := crypto.GenerateKey()
		consensusKey, _ := blst.RandKey()
		committeeMember := types.CommitteeMember{
			Address:           crypto.PubkeyToAddress(privateKey.PublicKey),
			VotingPower:       new(big.Int).SetUint64(1),
			ConsensusKey:      consensusKey.PublicKey(),
			ConsensusKeyBytes: consensusKey.PublicKey().Marshal(),
			Index:             uint64(i),
		}
		c.Members = append(c.Members, committeeMember)
		pkeys[i] = privateKey
		consensusKeys[i] = consensusKey
	}
	return c, consensusKeys, pkeys
}

func newBlockHeader(height uint64, committee *types.Committee) *types.Header {
	// use random nonce to create different blocks
	var nonce types.BlockNonce
	for i := 0; i < len(nonce); i++ {
		nonce[i] = byte(rand.Intn(256)) //nolint
	}

	var epoch types.Epoch
	epoch.Committee = committee
	epoch.PreviousEpochBlock = common.Big0
	epoch.NextEpochBlock = new(big.Int).SetUint64(height + 30)

	header := &types.Header{
		Number: new(big.Int).SetUint64(height),
		Nonce:  nonce,
	}

	header.Epoch = &epoch

	if err := header.Epoch.Committee.Enrich(); err != nil {
		panic(err)
	}

	return header
}

// new proposal with metadata, if the withValue is not nil, it will use the value as proposal, otherwise a
// random block will be used as the value for proposal.
func newValidatedProposalMessage(h uint64, r int64, vr int64, signer message.Signer, committee *types.Committee, withValue *types.Block, idx int) *message.Propose {
	block := withValue
	if withValue == nil {
		header := newBlockHeader(h, committee)
		block = types.NewBlockWithHeader(header)
	}
	return message.NewPropose(r, h, vr, block, signer, &committee.Members[idx])
}

func makeSigner(key blst.SecretKey) message.Signer {
	return func(hash common.Hash) blst.Signature {
		return key.Sign(hash[:])
	}
}

func newValidatedLightProposal(height uint64, r int64, vr int64, signer message.Signer, committee *types.Committee,
	block *types.Block, idx int) *message.LightProposal { //nolint
	return newValidatedProposalMessage(height, r, vr, signer, committee, block, idx).ToLight()
}

func newValidatedPrecommit(r int64, height uint64, v common.Hash, signer message.Signer,
	s *types.CommitteeMember, cSize int) *message.Precommit {
	return message.NewPrecommit(r, height, v, signer, s, cSize)
}

func newValidatedPrevote(r int64, height uint64, v common.Hash, signer message.Signer,
	s *types.CommitteeMember, cSize int) *message.Prevote {
	return message.NewPrevote(r, height, v, signer, s, cSize)
}

func aggregatedPreVote(numOfSigners int, h uint64, r int64, v common.Hash, keys []blst.SecretKey,
	committee *types.Committee) *message.Prevote {
	var votes []message.Vote
	for i := 0; i < numOfSigners && i < committee.Len(); i++ {
		preVote := newValidatedPrevote(r, h, v, makeSigner(keys[i]), &committee.Members[i], committee.Len())
		votes = append(votes, preVote)
	}
	return message.AggregatePrevotesSingle(votes)
}

// testEngine is a rule engine over a real message store which the test can fill.
type testEngine struct {
	*ruleEngine
	msgStore *engineCore.MsgStore
}

// testFD is the rule engine over an empty store, with no block committed (the original used an empty chain).
func testFD() *testEngine {
	ms := engineCore.NewMsgStore()
	return &testEngine{ruleEngine: &ruleEngine{msgStore: ms, logger: log.Root()}, msgStore: ms}
}
