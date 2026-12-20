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

package backend

import (
	"bytes"
	"context"
	"errors"
	"math"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/rpc"
	"go-smilo/src/blockchain/smilobft/trie"
)

const (
	inmemoryPeers    = 40
	inmemoryMessages = 1024
)

var (
	// errInvalidProposal is returned when a proposal is malformed.
	errInvalidProposal = errors.New("invalid proposal")
	// errUnknownBlock is returned when the list of validators is requested for a block
	// that is not part of the local blockchain.
	errUnknownBlock = errors.New("unknown block")
	// errUnauthorized is returned if a header is proposed by an entity which is not a validator.
	errUnauthorized = errors.New("unauthorized")
	// errInvalidDifficulty is returned if the difficulty of a block is not 1
	errInvalidDifficulty = errors.New("invalid difficulty")
	// errInvalidExtraDataFormat is returned when the extra data format is incorrect
	errInvalidExtraDataFormat = errors.New("invalid extra data format")
	// errInvalidMixDigest is returned if a block's mix digest is not the HotStuff digest.
	errInvalidMixDigest = errors.New("invalid HotStuff mix digest")
	// errInvalidNonce is returned if a block's nonce is not zero (validator votes are in the extra data).
	errInvalidNonce = errors.New("invalid nonce")
	// errInvalidUncleHash is returned if a block contains an non-empty uncle list.
	errInvalidUncleHash = errors.New("non empty uncle hash")
	// errInconsistentValidatorSet is returned if the validators of the header are not the ones of the chain
	errInconsistentValidatorSet = errors.New("inconsistent validator set")
	// errInvalidTimestamp is returned if the timestamp of a block is lower than the previous block's timestamp + the minimum block period.
	errInvalidTimestamp = errors.New("invalid timestamp")
	// errMismatchTxhashes is returned if the TxHash in header is mismatch.
	errMismatchTxhashes = errors.New("mismatch transactions hashes")
	// errProposalNotOnHead is returned for a proposal which does not extend the head of the chain.
	errProposalNotOnHead = errors.New("the proposed block does not extend the head of the chain")
	// errVoteNotSupported is returned for a header with a validator vote before the block of the validator votes.
	errVoteNotSupported = errors.New("validator votes are not active at this block")
	// errInvalidRound is returned for a round which does not fit the header.
	errInvalidRound     = errors.New("invalid round")
	errWaitTransactions = errors.New("waiting for transactions")
)

var (
	defaultDifficulty = big.NewInt(1)
	nilUncleHash      = types.CalcUncleHash(nil) // Always Keccak256(RLP([])) as uncles are meaningless outside of PoW.
	emptyNonce        = types.BlockNonce{}
	now               = time.Now
)

// Author retrieves the Ethereum address of the validator which proposed the block: the coinbase. The validators which
// committed it sign the hash of the header with the coinbase in it, so it is not a claim of the proposer alone.
func (sb *Backend) Author(header *types.Header) (common.Address, error) {
	return header.Coinbase, nil
}

// VerifyHeader checks whether a header conforms to the consensus rules of a given engine.
func (sb *Backend) VerifyHeader(headerChain consensus.ChainHeaderReader, header *types.Header, seal bool) error {
	chain := consensus.ToChainReader(headerChain)
	return sb.verifyHeader(chain, header, nil)
}

// verifyHeader checks whether a header conforms to the consensus rules. The caller may optionally pass in a batch of
// parents (ascending order) to avoid looking those up from the database, for batches of new headers.
func (sb *Backend) verifyHeader(chain consensus.ChainReader, header *types.Header, parents []*types.Header) error {
	if header.Number == nil {
		return errUnknownBlock
	}
	if err := consensus.VerifyNumber(chain, header); err != nil {
		return err
	}
	if err := misc.VerifyWithdrawalsHash(chain.Config(), header); err != nil {
		return err
	}

	// Don't waste time checking blocks from the future
	if header.Time > uint64(now().Unix()) {
		log.Warn("HotStuff: block from the future", "header.Time", header.Time, "now", now().Unix())
		return consensus.ErrFutureBlock
	}

	// the block number says which form the header has
	if header.MixDigest != sb.digest(header.Number.Uint64()) {
		return errInvalidMixDigest
	}
	said, err := types.ReadHeaderValidators(header)
	if err != nil {
		return errInvalidExtraDataFormat
	}
	if err := sb.voting.VerifyVote(header.Number.Uint64(), header.Coinbase, said); errors.Is(err, valvote.ErrNotActive) {
		return errVoteNotSupported
	} else if err != nil {
		return err
	}
	if header.Nonce != emptyNonce {
		return errInvalidNonce
	}
	if header.UncleHash != nilUncleHash {
		return errInvalidUncleHash
	}
	if header.Difficulty == nil || header.Difficulty.Cmp(defaultDifficulty) != 0 {
		return errInvalidDifficulty
	}

	return sb.verifyCascadingFields(chain, header, parents)
}

// verifyCascadingFields verifies all the header fields that depend on the parent.
func (sb *Backend) verifyCascadingFields(chain consensus.ChainReader, header *types.Header, parents []*types.Header) error {
	// The genesis block is the always valid dead-end
	number := header.Number.Uint64()
	if number == 0 {
		return nil
	}
	var parent *types.Header
	if len(parents) > 0 {
		parent, parents = parents[len(parents)-1], parents[:len(parents)-1]
	} else {
		parent = chain.GetHeader(header.ParentHash, number-1)
	}
	if parent == nil || parent.Number.Uint64() != number-1 || parent.Hash() != header.ParentHash {
		return consensus.ErrUnknownAncestor
	}
	if parent.Time+sb.config.BlockPeriod > header.Time {
		return errInvalidTimestamp
	}
	// the fields of the Cancun fork (EIP-4844, EIP-4788), only from the fork on
	if err := misc.VerifyBFTCancunHeader(chain.Config(), parent, header); err != nil {
		return err
	}
	// gas limit, gas used and base fee
	if err := eip1559.VerifyBFTGasHeader(chain.Config(), parent, header); err != nil {
		return err
	}

	validators, err := validatorsOf(parent)
	if err != nil {
		return err
	}
	// The validators of the header validate the next block: the ones of the parent, changed by the vote of this header
	if err := sb.voting.Verify(chain, header, parent, parents); errors.Is(err, valvote.ErrValidators) {
		return errInconsistentValidatorSet
	} else if err != nil {
		return err
	}
	if err := verifySigner(header, validators); err != nil {
		return err
	}
	if sb.voting.Keyed(number) {
		return sb.verifyAggregate(chain, header, parent, parents)
	}
	extra, err := types.ExtractQBFTExtra(header)
	if err != nil {
		return err
	}
	return verifyCommittedSeals(header, extra, validators)
}

// validatorsOf is the validator set which the header names: the one which validates the block after it.
func validatorsOf(header *types.Header) ([]common.Address, error) {
	said, err := types.ReadHeaderValidators(header)
	if err != nil {
		return nil, err
	}
	return said.Validators, nil
}

// digest is the mix digest of the header of the block with this number.
func (sb *Backend) digest(number uint64) common.Hash {
	if sb.voting.Keyed(number) {
		return types.HotStuffBLSDigest
	}
	return types.HotStuffDigest
}

// verifySigner checks that the proposer of the block is a validator.
func verifySigner(header *types.Header, validators []common.Address) error {
	if header.Number.Uint64() == 0 {
		return errUnknownBlock
	}
	for _, v := range validators {
		if v == header.Coinbase {
			return nil
		}
	}
	return errUnauthorized
}

// verifyCommittedSeals checks that a quorum of validators signed the hash of the block with the round of the header,
// each once: the seals of validators which are not in the set, or twice from one, make the block invalid.
func verifyCommittedSeals(header *types.Header, extra *types.QBFTExtra, validators []common.Address) error {
	if header.Number.Uint64() == 0 {
		return nil
	}
	if len(extra.CommittedSeal) == 0 {
		return types.ErrEmptyCommittedSeals
	}
	// more seals than validators: some are repeated, and recovering each of them costs a signature check
	if len(extra.CommittedSeal) > len(validators) {
		return types.ErrInvalidCommittedSeals
	}
	committers, err := types.QBFTAddressesOfSeals(header)
	if err != nil {
		return err
	}
	remaining := make(map[common.Address]struct{}, len(validators))
	for _, v := range validators {
		remaining[v] = struct{}{}
	}
	for _, addr := range committers {
		if _, ok := remaining[addr]; !ok {
			return types.ErrInvalidCommittedSeals
		}
		delete(remaining, addr)
	}
	if len(committers) < hsCore.QuorumSize(len(validators)) {
		return types.ErrInvalidCommittedSeals
	}
	return nil
}

// VerifyHeaders is similar to VerifyHeader, but verifies a batch of headers concurrently. The method returns a quit
// channel to abort the operations and a results channel to retrieve the async verifications (in the order of the input).
func (sb *Backend) VerifyHeaders(headerChain consensus.ChainHeaderReader, headers []*types.Header, seals []bool) (chan<- struct{}, <-chan error) {
	chain := consensus.ToChainReader(headerChain)
	abort := make(chan struct{})
	results := make(chan error, len(headers))
	go func() {
		for i, header := range headers {
			err := sb.verifyHeader(chain, header, headers[:i])
			select {
			case <-abort:
				return
			case results <- err:
			}
		}
	}()
	return abort, results
}

// VerifyUncles verifies that the given block's uncles conform to the consensus rules of a given engine.
func (sb *Backend) VerifyUncles(chain consensus.ChainReader, block *types.Block) error {
	if len(block.Uncles()) > 0 {
		return errInvalidUncleHash
	}
	return nil
}

// VerifySeal checks the proposer of the header (the seals are checked with the header).
func (sb *Backend) VerifySeal(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	chain := consensus.ToChainReader(headerChain)
	number := header.Number.Uint64()
	if number == 0 {
		return errUnknownBlock
	}
	if header.Difficulty.Cmp(defaultDifficulty) != 0 {
		return errInvalidDifficulty
	}
	parent := chain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	validators, err := validatorsOf(parent)
	if err != nil {
		return err
	}
	return verifySigner(header, validators)
}

// Prepare initializes the consensus fields of a block header according to the rules of the engine.
func (sb *Backend) Prepare(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	chain := consensus.ToChainReader(headerChain)
	header.Coinbase = sb.address
	header.Nonce = emptyNonce
	header.MixDigest = sb.digest(header.Number.Uint64())
	header.Difficulty = defaultDifficulty

	number := header.Number.Uint64()
	parent := chain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	said, err := sb.voting.Prepare(chain, parent, sb.address)
	if err != nil {
		log.Error("HotStuff: no validators for the block after the parent", "err", err)
		return err
	}
	if err := sb.setExtra(header, said); err != nil {
		return err
	}

	header.Time = parent.Time + sb.config.BlockPeriod
	if int64(header.Time) < time.Now().Unix() {
		header.Time = uint64(time.Now().Unix())
	}
	return nil
}

// Finalize assembles the final block: no rewards, no uncles, no withdrawals. The validator set is the one of the parent.
func (sb *Backend) Finalize(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
	uncles []*types.Header, receipts []*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, error) {
	if len(withdrawals) > 0 {
		return nil, errors.New("withdrawals are not supported by the engine")
	}
	header.Root = state.IntermediateRoot(chain.Config().IsEIP158(header.Number))
	header.UncleHash = nilUncleHash
	return types.NewBlock(header, &types.Body{Transactions: txs, Withdrawals: withdrawals}, receipts, trie.NewStackTrie(nil)), nil
}

// Seal hands the block to the core and waits for the quorum: the block which comes back has the committed seals.
func (sb *Backend) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	header := block.Header()
	number := header.Number.Uint64()

	if _, v := sb.Validators(number).GetByAddress(sb.address); v == nil {
		// on a chain whose validators vote a node can mine before it is added
		log := sb.logger.Error
		if sb.voting.Configured() {
			log = sb.logger.Debug
		}
		log("Seal, bail out: not a validator", "addr", sb.address.String())
		return nil, errUnauthorized
	}
	if parent := chain.GetHeader(header.ParentHash, number-1); parent == nil {
		return nil, consensus.ErrUnknownAncestor
	}

	// wait for the timestamp of header, use this to adjust the block period
	delay := time.Unix(int64(header.Time), 0).Sub(now())
	select {
	case <-time.After(delay):
	case <-stop:
		return nil, nil
	}

	if len(block.Transactions()) == 0 && block.Number().Cmp(sb.config.MinBlocksEmptyMining) >= 0 {
		return nil, errWaitTransactions
	}

	// get the proposed block hash and clear it if the seal() is completed.
	sb.sealMu.Lock()
	sb.setProposed(block.Hash())
	clear := func() {
		sb.setProposed(common.Hash{})
		sb.sealMu.Unlock()
	}
	defer clear()

	// post block into the core
	go sb.EventMux().Post(istanbul.RequestEvent{Proposal: block})

	for {
		select {
		case result := <-sb.commitChannel():
			// if the block hash and the hash from channel are the same, return the result. Otherwise, keep waiting.
			if result != nil && block.Hash() == result.Hash() {
				return result, nil
			}
		case <-stop:
			return nil, nil
		}
	}
}

// CalcDifficulty is the difficulty adjustment algorithm: every block has difficulty 1.
func (sb *Backend) CalcDifficulty(headerChain consensus.ChainHeaderReader, time uint64, parent *types.Header) *big.Int {
	return defaultDifficulty
}

// APIs returns the RPC APIs this consensus engine provides.
func (sb *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	chain := consensus.ToChainReader(headerChain)
	return []rpc.API{{
		Namespace: "hotstuff",
		Version:   "1.0",
		Service:   &API{chain: chain, hotstuff: sb},
		Public:    true,
	}}
}

// Start implements consensus.BFT.Start
func (sb *Backend) Start(_ context.Context, chain consensus.ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error {
	sb.coreMu.Lock()
	defer sb.coreMu.Unlock()
	if sb.coreStarted {
		return istanbul.ErrStartedEngine
	}

	// clear previous data
	sb.resetCommitChannel()

	sb.blockchain = chain.(*core.BlockChain)
	sb.currentBlock = currentBlock
	sb.hasBadBlock = hasBadBlock

	if err := sb.core.Start(); err != nil {
		return err
	}
	sb.coreStarted = true
	return nil
}

// Stop implements consensus.BFT.Stop
func (sb *Backend) Stop() error {
	sb.coreMu.Lock()
	defer sb.coreMu.Unlock()
	if !sb.coreStarted {
		return istanbul.ErrStoppedEngine
	}
	if err := sb.core.Stop(); err != nil {
		return err
	}
	sb.coreStarted = false
	return nil
}

// retrieveSavedValidators is the validator set of the block with the given number: the one the header before it names.
func (sb *Backend) retrieveSavedValidators(number uint64, chain consensus.ChainReader) ([]common.Address, error) {
	if number == 0 {
		number = 1
	}
	header := chain.GetHeaderByNumber(number - 1)
	if header == nil {
		sb.logger.Error("HotStuff: unknown header", "number", number-1)
		return nil, errUnknownBlock
	}
	return validatorsOf(header)
}

func (sb *Backend) SealHash(header *types.Header) common.Hash {
	return header.SealHashWithRound(0)
}

// setExtra writes what the header says into its extra data, without seals, in the form of its digest.
func (sb *Backend) setExtra(header *types.Header, said *types.HeaderValidators) error {
	if header.MixDigest != types.HotStuffBLSDigest {
		return types.SetQBFTExtra(header, &types.QBFTExtra{Validators: said.Validators, Vote: said.Vote, CommittedSeal: [][]byte{}})
	}
	extra := &types.BLSExtra{Validators: said.Validators, Keys: said.Keys, Signature: []byte{}, Signers: []byte{}}
	if v := said.Vote; v != nil {
		extra.Vote = &types.BLSVote{RecipientAddress: v.RecipientAddress, VoteType: v.VoteType, Key: said.Key, Proof: said.Proof}
	}
	return types.SetBLSExtra(header, extra)
}

// writeCommittedSeals puts the seals and the round into the header of the block.
// With BLS certificates the seals are two: the aggregate and the bitmap of the signers.
func writeCommittedSeals(header *types.Header, seals [][]byte, round *big.Int) error {
	if len(seals) == 0 {
		return types.ErrEmptyCommittedSeals
	}
	if round == nil || !round.IsUint64() || round.Uint64() > math.MaxUint32 {
		return errInvalidRound
	}
	if header.MixDigest == types.HotStuffBLSDigest {
		if len(seals) != 2 || len(seals[0]) != blst.BLSSignatureLength || len(seals[1]) == 0 {
			return types.ErrInvalidCommittedSeals
		}
		extra, err := types.ExtractBLSExtra(header)
		if err != nil {
			return err
		}
		extra.Signature, extra.Signers, extra.Round = bytes.Clone(seals[0]), bytes.Clone(seals[1]), uint32(round.Uint64())
		return types.SetBLSExtra(header, extra)
	}
	for _, seal := range seals {
		if len(seal) != types.BFTExtraSeal {
			return types.ErrInvalidCommittedSeals
		}
	}
	extra, err := types.ExtractQBFTExtra(header)
	if err != nil {
		return err
	}
	extra.CommittedSeal = make([][]byte, len(seals))
	for i := range seals {
		extra.CommittedSeal[i] = bytes.Clone(seals[i])
	}
	extra.Round = uint32(round.Uint64())
	return types.SetQBFTExtra(header, extra)
}

// ProtocolOld implements consensus.BFT: the name and the message codes of the eth protocol the engine runs over.
func (sb *Backend) ProtocolOld() consensus.Protocol {
	return consensus.HotStuffProtocol
}

// The hash of the block which Seal waits for and the channel it waits on are read by the core goroutine in Commit
// while Seal and Start change them: proposedMu holds them (not sealMu, which Seal holds for its whole wait).
func (sb *Backend) setProposed(hash common.Hash) {
	sb.proposedMu.Lock()
	sb.proposedBlockHash = hash
	sb.proposedMu.Unlock()
}

func (sb *Backend) commitChannel() chan *types.Block {
	sb.proposedMu.Lock()
	defer sb.proposedMu.Unlock()
	return sb.commitCh
}

func (sb *Backend) resetCommitChannel() {
	sb.proposedMu.Lock()
	defer sb.proposedMu.Unlock()
	sb.proposedBlockHash = common.Hash{}
	if sb.commitCh != nil {
		close(sb.commitCh)
	}
	sb.commitCh = make(chan *types.Block, 1)
}

// sendToSeal gives the block to Seal when it waits for this very block and can take it at once.
func (sb *Backend) sendToSeal(block *types.Block) bool {
	sb.proposedMu.Lock()
	defer sb.proposedMu.Unlock()
	if sb.proposedBlockHash != block.Hash() || sb.commitCh == nil {
		return false
	}
	select {
	case sb.commitCh <- block:
		return true
	default:
		return false
	}
}
