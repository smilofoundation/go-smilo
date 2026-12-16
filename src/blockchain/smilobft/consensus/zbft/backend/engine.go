package backend

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	tendermintCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"math/big"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
	"go-smilo/src/blockchain/smilobft/trie"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// ErrStartedEngine is returned if the engine is already started
var ErrStartedEngine = errors.New("started engine")

var (
	// errInvalidProposal is returned when a proposal is malformed.
	//errInvalidProposal = errors.New("invalid proposal")
	// errUnknownBlock is returned when the list of committee is requested for a block
	// that is not part of the local blockchain.
	errUnknownBlock = errors.New("unknown block")
	// errUnauthorized is returned if a header is signed by a non authorized entity.
	errUnauthorized = errors.New("unauthorized")
	// errInvalidCoinbase is returned if the signer is not the coinbase address,
	errInvalidCoinbase = errors.New("invalid coinbase")
	// errInvalidDifficulty is returned if the difficulty of a block is not 1
	errInvalidDifficulty = errors.New("invalid difficulty")
	// errInvalidMixDigest is returned if a block's mix digest is not BFT digest.
	errInvalidMixDigest = errors.New("invalid BFT mix digest")
	// errInvalidNonce is returned if a block's nonce is invalid
	errInvalidNonce = errors.New("invalid nonce")
	// errInvalidUncleHash is returned if a block contains a non-empty uncle list.
	errInvalidUncleHash = errors.New("non empty uncle hash")
	errUnexpectedReveal = errors.New("a reveal in the header of a chain without terms")
	// errInvalidTimestamp is returned if the timestamp of a block is lower than the previous block's timestamp + the minimum block period.
	errInvalidTimestamp = errors.New("invalid timestamp")
	// errInvalidRound is returned if the round exceed maximum round number.
	errInvalidRound = errors.New("invalid round")
	// errWithdrawalsNotSupported is returned if a block has withdrawals: the engine has none to give.
	errWithdrawalsNotSupported  = errors.New("withdrawals are not supported by the tendermint engine")
	errNotEmptyActivityProof    = errors.New("activity proof should be empty")
	errInvalidActivityProof     = errors.New("invalid activity proof")
	errInvalidQuorumCertificate = errors.New("invalid quorum certificate")
	errEmptyQuorumCertificate   = errors.New("empty quorum certificate")
	errCannotFindHash           = errors.New("cannot find hash")
)
var (
	defaultDifficulty             = big.NewInt(1)
	allowedFutureBlockTimeSeconds = int64(1)
	nilUncleHash                  = types.CalcUncleHash(nil) // Always Keccak256(RLP([])) as uncles are meaningless outside of PoW.
	emptyNonce                    = types.BlockNonce{}
	now                           = time.Now
	sealDelayBg                   = bufferedGauge{} // injected sleep delay before producing new candidate block
)

// Author retrieves the Ethereum address of the account that minted the given
// block.
func (sb *Backend) Author(header *types.Header) (common.Address, error) {
	return header.Coinbase, nil
}

// VerifyHeader checks whether a header conforms to the consensus rules of a
// given engine. Verifying the seal may be done optionally here, or explicitly
// via the VerifySeal method.
func (sb *Backend) VerifyHeader(chain consensus.ChainHeaderReader, header *types.Header, _ bool) error {
	// Short circuit if the header is known, or its parent not
	number := header.Number.Uint64()
	if chain.GetHeader(header.Hash(), number) != nil {
		return nil
	}
	parent := chain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}

	// get the epoch information for the header we are verifying
	epoch, err := chain.EpochByHeight(header.Number.Uint64())
	if err != nil {
		return fmt.Errorf("cannot fetch epoch information for height %d: %w", header.Number.Uint64(), err)
	}

	hash := func(h uint64) (common.Hash, error) {
		targetHeader := sb.BlockChain().GetHeaderByNumber(h)
		if targetHeader == nil {
			return common.Hash{}, errCannotFindHash
		}
		return targetHeader.Hash(), nil
	}

	return sb.verifyHeader(chain.Config(), header, parent, epoch, hash)
}

type HashGetter func(h uint64) (common.Hash, error)

// verifyHeader checks whether a header conforms to the consensus rules. It expects the parent header to always be != nil.
// it cannot be used to verify the genesis header.
func (sb *Backend) verifyHeader(config *params.ChainConfig, header *types.Header, parent *types.Header,
	epoch *types.EpochInfo, hash HashGetter) error {
	if header.Round > constants.MaxRound {
		return errInvalidRound
	}
	if err := misc.VerifyWithdrawalsHash(config, header); err != nil {
		return err
	}
	// Don't waste time checking blocks from the future
	if header.Time > uint64(now().Unix()+allowedFutureBlockTimeSeconds) {
		return consensus.ErrFutureBlock
	}

	// check the chain is coherent
	if parent.Number.Uint64() != header.Number.Uint64()-1 || parent.Hash() != header.ParentHash {
		return consensus.ErrUnknownAncestor
	}
	// Ensure that the block's timestamp isn't too close to it's parent
	if parent.Time+1 > header.Time { // Todo : fetch block period from contract
		return errInvalidTimestamp
	}

	// Ensure that the coinbase is valid
	if header.Nonce != emptyNonce {
		return errInvalidNonce
	}
	// Ensure that the mix digest is zero as we don't have fork protection currently
	if header.MixDigest != types.ZBFTDigest {
		return errInvalidMixDigest
	}
	// a reveal is the contribution of a member to the seed of a chain with terms: nowhere else it means anything, and a block which
	// carries one only to be bigger is not valid
	if header.Reveal != nil && !sb.zbft.Terms() {
		return errUnexpectedReveal
	}
	// Ensure that the block doesn't contain interface{} uncles which are meaningless in BFT
	if header.UncleHash != nilUncleHash {
		return errInvalidUncleHash
	}
	// Ensure that the block's difficulty is meaningful (may not be correct at this point)
	if header.Difficulty == nil || header.Difficulty.Cmp(defaultDifficulty) != 0 {
		return errInvalidDifficulty
	}
	// Verify that the gas limit is <= 2^63-1
	if header.GasLimit > params.MaxGasLimit {
		return fmt.Errorf("invalid gasLimit: have %v, max %v", header.GasLimit, params.MaxGasLimit)
	}
	// Verify that the gasUsed is <= gasLimit
	if header.GasUsed > header.GasLimit {
		return fmt.Errorf("invalid gasUsed: have %d, gasLimit %d", header.GasUsed, header.GasLimit)
	}

	// header number should pass the corresponding epoch boundary check.
	if header.Number.Uint64() <= epoch.EpochBlock.Uint64() || header.Number.Uint64() > epoch.NextEpochBlock.Uint64() {
		sb.logger.Error("header is out of epoch range",
			"height", header.Number.Uint64(), "epochBlock", epoch.EpochBlock.Uint64(), "nextEpochBlock", epoch.NextEpochBlock.Uint64())
		return consensus.ErrOutOfEpochRange
	}

	// Autonity runs with London from genesis. go-smilo has London off in every network (SmiloPay pays the
	// gas), so the EIP-1559 attributes are checked only where a chain config turns the fork on.
	if config.IsLondon(header.Number) {
		if err := eip1559.VerifyEIP1559Header(config, parent, header); err != nil {
			// Verify the header's EIP-1559 attributes.
			return err
		}
	}

	// the fields of the Cancun fork (EIP-4844, EIP-4788), only from the fork on
	if err := misc.VerifyBFTCancunHeader(config, parent, header); err != nil {
		return err
	}

	// epoch bi-direction link check for epoch header and its parent epoch header.
	if header.IsEpochHeader() {
		if epoch.NextEpochBlock.Uint64() != header.Number.Uint64() || header.Epoch.PreviousEpochBlock.Uint64() != epoch.EpochBlock.Uint64() {
			sb.logger.Error("epoch header failed bi-direction check",
				"height", header.Number.Uint64(), "epochBlock", epoch.EpochBlock.Uint64(), "nextEpochBlock", epoch.NextEpochBlock.Uint64(), "previousEpochBlock", header.Epoch.PreviousEpochBlock.Uint64())
			return consensus.ErrInvalidEpochBoundary
		}
	}

	// check proposer seal, quorum certificate and activity proof
	return sb.verifyHeaderSignatures(header, epoch, hash)
}

// verifyHeaderSignatures verifies the proposer seal, quorum certificate and activity proof
func (sb *Backend) verifyHeaderSignatures(header *types.Header, epoch *types.EpochInfo, hash HashGetter) error {
	if err := sb.verifySigner(header, epoch.Committee); err != nil {
		return err
	}

	if err := sb.verifyActivityProof(header, epoch, hash); err != nil {
		return fmt.Errorf("error while validating header activity proof: %w", err)
	}

	return sb.verifyQuorumCertificate(header, epoch.Committee)
}

// activityStart is the block before the first one whose votes the committee of the height signed: the last block of the epoch before, or
// the block before a recovery fork inside the epoch (the votes of the blocks before the fork are the old committee's, so the proof of a
// block of the fork can not rest on them).
func (sb *Backend) activityStart(epoch *types.EpochInfo, height uint64) uint64 {
	start := epoch.EpochBlock.Uint64()
	if sb.zbft != nil {
		if f := sb.zbft.RecoveryAt(height, start); f != nil {
			return f.Block - 1
		}
	}
	return start
}

// verify activity proof during header verification
func (sb *Backend) verifyActivityProof(header *types.Header, epoch *types.EpochInfo, hash HashGetter) error {
	mustBeEmpty := header.Number.Uint64() <= sb.activityStart(epoch, header.Number.Uint64())+epoch.OmissionDelta.Uint64()

	if mustBeEmpty && header.ActivityProof != nil {
		return errNotEmptyActivityProof
	}

	if header.ActivityProof != nil {
		targetHeight := header.Number.Uint64() - epoch.OmissionDelta.Uint64()
		targetHash, err := hash(targetHeight)
		if err != nil {
			return err
		}
		headerSeal := message.PrepareCommittedSeal(targetHash, int64(header.ActivityProofRound), new(big.Int).SetUint64(targetHeight))
		_, _, err = header.ActivityProof.Validate(headerSeal, epoch.Committee, true)
		if err != nil {
			return errors.Join(errInvalidActivityProof, err)
		}
	}
	return nil
}

// VerifyHeaders is similar to VerifyHeader, but verifies a batch of headers
// concurrently. The method returns a quit channel to abort the operations and
// a results channel to retrieve the async verifications (the order is that of
// the input slice).
func (sb *Backend) VerifyHeaders(chain consensus.ChainHeaderReader, headers []*types.Header, _ []bool) (chan<- struct{}, <-chan error) {
	abort := make(chan struct{}, 1)
	results := make(chan error, len(headers))

	hash := func(h uint64) (common.Hash, error) {
		var targetHeader *types.Header
		if h >= headers[0].Number.Uint64() {
			index := h - headers[0].Number.Uint64()
			if index < uint64(len(headers)) {
				targetHeader = headers[index]
			}
		} else {
			targetHeader = sb.BlockChain().GetHeaderByNumber(h)
		}
		if targetHeader == nil {
			return common.Hash{}, errCannotFindHash
		}
		return targetHeader.Hash(), nil
	}

	go func() {
		firstHeight := headers[0].Number.Uint64()
		epoch, err := chain.EpochByHeight(firstHeight)
		// short circuit, if we cannot find the correct epoch for the 1st header, we quit this batch of verification.
		if err != nil {
			sb.logger.Error("VerifyHeaders", "cannot find epoch for the 1st header of the batch: ", err.Error(), "height", firstHeight)
			results <- err
			return
		}
		chainConfig := chain.Config()

		for i, header := range headers {
			var parent *types.Header
			switch {
			case i > 0:
				parent = headers[i-1]
			case i == 0:
				parent = chain.GetHeaderByHash(header.ParentHash)
			}

			if parent == nil {
				err = consensus.ErrUnknownAncestor
			} else {
				// check header against parent and parent epoch head. The committee of a recovery fork holds from its block to the end of
				// its epoch: a batch follows the epochs of the headers, so it is applied to each header.
				headerEpoch, rerr := core.ZBFTRecoveryEpoch(chainConfig, epoch, header.Number.Uint64())
				if rerr != nil {
					err = rerr
				} else {
					err = sb.verifyHeader(chainConfig, header, parent, headerEpoch, hash)
				}
			}

			if err != nil {
				sb.logger.Error("VerifyHeaders, error verifying header", "error", err)
			}

			// cross epoch header check, update the committee and epoch boundary if current header is an epoch head.
			// the verification behind this header will be continued with the updated epoch info.
			if header.IsEpochHeader() {
				epoch = &types.EpochInfo{
					Epoch:      *header.Epoch,
					EpochBlock: header.Number,
				}
			}

			select {
			case <-abort:
				return
			case results <- err:
			}
		}
	}()

	return abort, results
}

// VerifyUncles verifies that the given block's uncles conform to the consensus
// rules of a given engine.
func (sb *Backend) VerifyUncles(chain consensus.ChainReader, block *types.Block) error {
	if len(block.Uncles()) > 0 {
		return errInvalidUncleHash
	}
	return nil
}

// verifySigner checks that the signer is part of the committee.
func (sb *Backend) verifySigner(header *types.Header, committee *types.Committee) error {
	// resolve the authorization key and check against signers
	signer, err := types.ECRecover(header)
	if err != nil {
		return err
	}
	// with terms the signer is a term key and the fees go to its staker: that is checked where the state is (checkPayout)
	if header.Coinbase != signer && !sb.zbft.Terms() {
		return errInvalidCoinbase
	}
	// Signer should be in the validator set of previous block's extraData.
	if committee.MemberByAddress(signer) != nil {
		return nil
	}
	return errUnauthorized
}

// verifyQuorumCertificate validates that the quorum certificate for header come from
// committee members and that the voting power constitute a quorum.
func (sb *Backend) verifyQuorumCertificate(header *types.Header, committee *types.Committee) error {
	// un-finalized proposals will have quorum certificate set to nil
	if header.QuorumCertificate == nil {
		return errEmptyQuorumCertificate
	}
	// The data that was signed over for this block
	headerSeal := message.PrepareCommittedSeal(header.Hash(), int64(header.Round), header.Number)
	_, _, err := header.QuorumCertificate.Validate(headerSeal, committee, true)
	if err != nil {
		return errors.Join(errInvalidQuorumCertificate, err)
	}

	return nil
}

// Prepare initializes the consensus fields of a block header according to the
// rules of a particular engine. The changes are executed inline.
func (sb *Backend) Prepare(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	chain := consensus.ToChainReader(headerChain)
	parentHeader := chain.GetHeader(header.ParentHash, header.Number.Uint64()-1)
	if parentHeader == nil {
		return consensus.ErrUnknownAncestor
	}
	if sb.blockchain == nil {
		// the worker prepares its first block when the miner is created, before the engine is started
		sb.blockchain = chain.(*core.BlockChain)
	}
	header.Coinbase = sb.coinbase()
	header.Nonce = emptyNonce
	header.MixDigest = types.ZBFTDigest
	// use the same difficulty for all blocks
	header.Difficulty = defaultDifficulty

	// set header's timestamp
	// todo: block period from contract
	header.Time = parentHeader.Time + 1
	if int64(header.Time) < time.Now().Unix() {
		header.Time = uint64(time.Now().Unix())
	}

	// try fetching from the chain, this would fail on epoch boundary
	epochInfo, err := sb.EpochByHeight(header.Number.Uint64())
	if err != nil {
		// we are expected to land here on epoch boundaries
		epochInfo, err = sb.epochAtBoundary(parentHeader, header.Number)
		if err != nil {
			return fmt.Errorf("error while fetching epoch information for height %d: %w", header.Number.Uint64(), err)
		}
	}

	// assemble nodes' activity proof of height h from the msgs of h-delta
	proof, round, err := sb.assembleActivityProof(header.Number.Uint64(), epochInfo)
	if err != nil {
		return fmt.Errorf("error while assembling activity proof: %w", err)
	}
	header.ActivityProof = proof
	header.ActivityProofRound = round
	// the reveal of the member whose window this block is in, for the beacon
	header.Reveal = sb.pendingReveal(parentHeader, header.Number.Uint64(), epochInfo.Epoch.Committee)
	return nil
}

// assembleActivityProof assembles the nodes' activity proof of height `h` with the aggregated precommit
// of height: `h-delta`. The proposer is incentivised to include as many signers as possible.
// If the proposer does not have to OR cannot provide a valid activity proof, it should leave the proof empty (internal pointers set to nil)
func (sb *Backend) assembleActivityProof(h uint64, epochInfo *types.EpochInfo) (*types.AggregateSignature, uint64, error) {
	epochBlock := sb.activityStart(epochInfo, h)
	delta := epochInfo.OmissionDelta.Uint64()

	// for the 1st delta blocks of the epoch, the proposer does not have to provide an activity proof
	if h <= epochBlock+delta {
		sb.logger.Debug("Skip to assemble activity proof at the start of epoch", "height", h, "epochBlock", epochBlock)
		return nil, 0, nil
	}

	// after delta blocks, get quorum certificates from height h-delta.
	targetHeight := h - delta
	targetHeader := sb.BlockChain().GetHeaderByNumber(targetHeight)
	if targetHeader == nil {
		return nil, 0, fmt.Errorf("cannot find header by height %d", targetHeight)
	}
	targetRound := targetHeader.Round

	precommits := sb.MsgStore.GetPrecommits(targetHeight, func(m *message.Precommit) bool {
		return m.R() == int64(targetRound) && m.Value() == targetHeader.Hash()
	})

	// we should have provided an activity proof, but we do not have past messages
	if len(precommits) == 0 {
		sb.logger.Warn("Failed to provide activity valid activity proof as proposer", "height", h, "targetHeight", targetHeight, "targetRound", targetRound)
		return nil, 0, nil
	}

	votes := make([]message.Vote, len(precommits))
	for i, p := range precommits {
		votes[i] = p
	}

	aggregatePrecommit := message.AggregatePrecommitsSingle(votes)

	// if we do not have enough voting power, leave the proof empty
	quorum := bft.Quorum(epochInfo.Committee.TotalVotingPower())
	if aggregatePrecommit.Power().Cmp(quorum) < 0 {
		sb.logger.Warn("Failed to provide activity valid activity proof as proposer, not enough voting power", "height", h, "targetHeight", targetHeight, "targetRound", targetRound, "power", aggregatePrecommit.Power(), "quorum", quorum)
		return nil, 0, nil
	}

	return types.NewAggregateSignature(aggregatePrecommit.Signature().(*blst.BlsSignature), aggregatePrecommit.Signers()), targetRound, nil
}

// FinalizeEpoch runs the post-transaction state modifications of a block (the finalization of the protocol
// contracts), it does not modify the passed header. It returns the receipt of the finalization, which is the last
// one of the block, the epoch which starts with the block if the block is an epoch block, and the configuration of the
// contracts.
func (sb *Backend) FinalizeEpoch(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
	_ []*types.Header, receipts []*types.Receipt) (*types.Receipt, *types.Epoch, *types.ContractsConfig, error) {
	if sb.blockchain == nil {
		sb.blockchain = chain.(*core.BlockChain) // in the case of Finalize() called before the engine start()
	}
	state.SetTxContext(cmn.ACHash(header.Number), len(txs))
	if err := sb.checkPayout(header, state); err != nil {
		return nil, nil, nil, err
	}
	receipt, epochInfo, contractsConfig, err := sb.AutonityContractFinalize(header, chain, state, txs, receipts)
	if err != nil {
		return nil, nil, nil, err
	}
	return receipt, epochInfo, contractsConfig, nil
}

// Finalize runs interface{} post-transaction state modifications and assembles the final block: the finalization
// receipt is appended to the receipts of the block and the epoch, if the block ends one, is put in its header.
func (sb *Backend) Finalize(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
	uncles []*types.Header, receipts []*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, error) {
	block, _, err := sb.FinalizeAndAssemble(chain, header, state, txs, uncles, &receipts, withdrawals)
	return block, err
}

// FinalizeAndAssemble calls FinalizeEpoch to compute the post transaction state modifications and assembles the final
// block. The receipt of the finalization is appended to the receipts.
func (sb *Backend) FinalizeAndAssemble(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
	uncles []*types.Header, receipts *[]*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, *types.ContractsConfig, error) {
	if len(withdrawals) > 0 {
		return nil, nil, errWithdrawalsNotSupported
	}
	receipt, epochInfo, contractsConfig, err := sb.FinalizeEpoch(chain, header, state, txs, uncles, *receipts)
	if err != nil {
		sb.logger.Error("AutonityContractFinalize", "err", err.Error())
		return nil, nil, err
	}
	// a ZBFT chain has no receipt for the finalization: there is no contract to call
	if receipt != nil {
		*receipts = append(*receipts, receipt)
	}
	// No block rewards in BFT, so the state remains as is and uncles are dropped
	header.Root = state.IntermediateRoot(chain.Config().IsEIP158(header.Number))
	header.UncleHash = nilUncleHash
	header.Epoch = epochInfo

	// Assemble and return the final block for sealing
	return types.NewBlock(header, &types.Body{Transactions: txs, Withdrawals: withdrawals}, *receipts, trie.NewStackTrie(nil)), contractsConfig, nil
}

// AutonityContractFinalize is the finalization of a block of a ZBFT chain: there is no contract, so there is no receipt;
// it returns the epoch if the block ends the epoch, with the committee of the next one, and the config of the chain.
func (sb *Backend) AutonityContractFinalize(
	header *types.Header,
	_ consensus.ChainReader,
	db *state.StateDB,
	_ []*types.Transaction,
	_ []*types.Receipt,
) (*types.Receipt, *types.Epoch, *types.ContractsConfig, error) {
	epoch, contractsConfig, err := sb.finalizeNative(header, db)
	if err != nil {
		sb.logger.Error("ZBFT finalize", "err", err)
		return nil, nil, nil, err
	}
	return nil, epoch, contractsConfig, nil
}

// Seal generates a new block for the given input block with the local miner's
// seal place on top: it proposes the block and waits for the committed block.
func (sb *Backend) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	if !sb.coreRunning.Load() {
		return nil, ErrStoppedEngine
	}

	parent := chain.GetHeader(block.ParentHash(), block.NumberU64()-1)
	if parent == nil {
		return nil, consensus.ErrUnknownAncestor
	}

	// we do the validator authorization later, just before sending proposal
	block, err := sb.AddSeal(block)
	if err != nil {
		sb.logger.Error("sealing error", "err", err.Error())
		return nil, err
	}

	// wait for the timestamp of header, use this to adjust the block period
	delay := time.Unix(int64(block.Header().Time), 0).Sub(now())
	select {
	case <-time.After(delay):
		// nothing to do
	case <-sb.stopped:
		return nil, nil
	case <-stop:
		return nil, nil
	}

	// get the proposed block hash and clear it if the seal() is completed.
	sb.sealMu.Lock()
	sb.proposedBlockHash = block.Hash()
	defer func() {
		sb.proposedBlockHash = common.Hash{}
		sb.sealMu.Unlock()
	}()

	// post block into BFT engine
	sb.Post(events.NewCandidateBlockEvent{
		NewCandidateBlock: *block,
		CreatedAt:         time.Now(),
	})

	for {
		select {
		case result, ok := <-sb.commitCh:
			if !ok {
				// the engine was restarted
				return nil, nil
			}
			// if the block hash and the hash from channel are the same,
			// return the result. Otherwise, keep waiting the next hash.
			if result != nil && block.Hash() == result.Hash() {
				return result, nil
			}
			sb.logger.Error("Seal, the committed block is not the sealed one, waiting for the next one", "sealed", block.Hash())
		case <-sb.stopped:
			return nil, nil
		case <-stop:
			return nil, nil
		}
	}
}

func (sb *Backend) SetProposalVerifiedEventChan(proposalVerifiedCh chan<- *types.Block) {
	sb.proposalVerifiedCh = proposalVerifiedCh
}

func (sb *Backend) ProposalVerified(block *types.Block) {
	if sb.proposalVerifiedCh != nil {
		sb.proposalVerifiedCh <- block
	}
}

func (sb *Backend) IsProposalStateCached(hash common.Hash) bool {
	return sb.blockchain.IsProposalStateCached(hash)
}

// CalcDifficulty is the difficulty adjustment algorithm. It returns the difficulty
// that a new block should have based on the previous blocks in the blockchain and the
// current signer.
func (sb *Backend) CalcDifficulty(chain consensus.ChainHeaderReader, time uint64, parent *types.Header) *big.Int {
	return defaultDifficulty
}

func (sb *Backend) SetProposedBlockHash(hash common.Hash) {
	sb.proposedBlockHash = hash
}

func (sb *Backend) ProposedBlockHash() common.Hash {
	return sb.proposedBlockHash
}

// AddSeal update timestamp and signature of the block based on its number of transactions
func (sb *Backend) AddSeal(block *types.Block) (*types.Block, error) {
	header := block.Header()
	hashData := types.SigHash(header)
	signature, err := crypto.Sign(hashData[:], sb.sealKeyOf(header.Number.Uint64()))
	if err != nil {
		return nil, err
	}
	header.ProposerSeal = signature
	return block.WithSeal(header), nil
}

// APIs returns the RPC APIs this consensus engine provides.
func (sb *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	chain := consensus.ToChainReader(headerChain)
	return []rpc.API{{
		Namespace: "zbft",
		Version:   "1.0",
		Service:   &API{chain: chain, tendermint: sb},
		Public:    true,
	}, {
		Namespace: "zbftadmin",
		Version:   "1.0",
		Service:   &AdminAPI{tendermint: sb},
		Public:    false, // no effect in the rpc package: the module is off unless the operator lists zbftadmin in the modules of an endpoint
	}}
}

// Start implements consensus.tendermint.Start
func (sb *Backend) Start(ctx context.Context, chain consensus.ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error {
	if !sb.coreStarting.CompareAndSwap(false, true) {
		return ErrStartedEngine
	}

	sb.stopped = make(chan struct{})
	sb.UpdateStopChannel(sb.stopped)
	// clear previous data
	sb.proposedBlockHash = common.Hash{}
	sb.future.Lock()
	sb.future.heightThreshold = futureHeightThreshold(chain.(*core.BlockChain).Config())
	sb.future.nextEpochBlock = 0
	sb.future.epochPeriod = 0
	sb.future.Unlock()
	if sb.commitCh != nil {
		close(sb.commitCh)
	}
	sb.commitCh = make(chan *types.Block, 1)

	sb.blockchain = chain.(*core.BlockChain) // in the case of Finalize() called before the engine start()
	sb.currentBlock = currentBlock
	sb.hasBadBlock = hasBadBlock

	sb.router.Start(ctx, sb.BlockChain())

	sb.startRateLimiterGCRoutine()

	// the log of the height in progress: a restart takes the locks and the signed messages back
	if c, ok := sb.core.(interface{ SetWAL(tendermintCore.WAL) }); ok && sb.database != nil {
		c.SetWAL(newDBWAL(sb.database))
	}

	// Start Tendermint
	sb.core.Start(ctx)
	sb.aggregator.start(ctx)
	sb.coreRunning.CompareAndSwap(false, true)
	return nil
}

// Stop implements consensus.tendermint.Stop: it signals core to stop all background threads.
func (sb *Backend) Stop() error {
	if !sb.coreRunning.CompareAndSwap(true, false) {
		return ErrStoppedEngine
	}
	// We need to make sure we close sb.stopped before calling sb.core.Stop
	// otherwise we can end up with a deadlock where sb.core.Stop is waiting
	// for a routine to return from calling sb.AskSync but sb.AskSync will
	// never return because we did not close sb.stopped.
	close(sb.stopped)
	// Stop Tendermint
	sb.aggregator.stop()
	sb.core.Stop()
	sb.router.Stop()
	sb.wg.Wait()
	sb.coreStarting.CompareAndSwap(true, false)
	return nil
}

// Close implements consensus.Engine.Close. It stops the engine if it is running.
func (sb *Backend) Close() error {
	sb.relayCloseOnce.Do(func() {
		if sb.relayStop != nil {
			close(sb.relayStop)
		}
	})
	if err := sb.Stop(); err != nil && err != ErrStoppedEngine {
		return err
	}
	return nil
}

// ProtocolOld implements consensus.Engine.ProtocolOld
func (sb *Backend) ProtocolOld() consensus.Protocol {
	return consensus.ZBFTProtocol
}

func (sb *Backend) SealHash(header *types.Header) common.Hash {
	return types.SigHash(header)
}

func (sb *Backend) SetBlockchain(bc *core.BlockChain) {
	sb.blockchain = bc
	sb.currentBlock = bc.CurrentFullBlock
	sb.hasBadBlock = bc.HasBadBlock
}

func (sb *Backend) Jail(offender common.Address) {
	select {
	case sb.jailingCh <- offender:
	default:
		sb.logger.Warn("jailing channel full - cannot jail", "offender", offender)
	}
}

// note: not sure if jailing for more than current epoch is supported by the cleanup code currently
func (sb *Backend) jail(offender common.Address, epochOfJailing uint64) {
	if sb.IsJailed(offender) {
		return
	}

	sb.jailed.Lock()
	// the validator is in a perpetual jailed state
	// which should only be temporary until it gets updated at the next epoch event.
	sb.jailed.validators[offender] = epochOfJailing
	sb.jailed.Unlock()

	// persist in db
	jailedCount := rawdb.ReadJailedCount(sb.database, epochOfJailing)
	batch := sb.database.NewBatch()
	rawdb.WriteJailedAddress(batch, epochOfJailing, jailedCount, offender)
	rawdb.WriteJailedCount(batch, epochOfJailing, jailedCount+1)
	if err := batch.Write(); err != nil {
		sb.logger.Crit("Batch write failed", "err", err)
	}
}

func (sb *Backend) IsJailed(address common.Address) bool {
	sb.jailed.RLock()
	defer sb.jailed.RUnlock()
	_, ok := sb.jailed.validators[address]
	return ok
}

// coinbase is the account which gets the fees of the blocks of this node: the staker of its term key when the chain has terms (the
// payout of the node, `SetPayout`), else the address of the node.
func (sb *Backend) coinbase() common.Address {
	if sb.zbft.Terms() && sb.payout != (common.Address{}) {
		return sb.payout
	}
	return sb.Address()
}

// SetPayout gives the engine the account which gets the fees of the blocks the node proposes (a chain with terms).
func (sb *Backend) SetPayout(payout common.Address) {
	sb.payout = payout
}

// checkPayout is the rule of the fees of a chain with terms: the coinbase of a block is the staker of the term key which signed it.
// A block which is not signed yet (the one the node builds) is not checked: the node sets its own payout.
func (sb *Backend) checkPayout(header *types.Header, db *state.StateDB) error {
	if !sb.zbft.Terms() || len(header.ProposerSeal) == 0 {
		return nil
	}
	if sb.zbft.StageBOn() {
		// the key of a stage B seat has no staker: the fees of a block go to the pool of the term (reward-share-bps 10000), whatever the
		// coinbase says, so there is no payout to check
		return nil
	}
	signer, err := types.ECRecover(header)
	if err != nil {
		return err
	}
	staker, ok := staking.PayoutOf(db, signer)
	if !ok {
		return errUnauthorized
	}
	if header.Coinbase != staker {
		return errInvalidCoinbase
	}
	return nil
}

// SetTermKey gives the engine the secret keys of the node for a term: from the first block of the term the node votes and proposes with
// them (RotateKeys).
func (sb *Backend) SetTermKey(term uint64, seal *ecdsa.PrivateKey, bls blst.SecretKey) {
	sb.keyMu.Lock()
	defer sb.keyMu.Unlock()
	if sb.termKeys == nil {
		sb.termKeys = make(map[uint64]termSecret)
	}
	sb.termKeys[term] = termSecret{seal: seal, bls: bls}
}

// sealKeyOf is the seal key which signs the block of a height: the key of the term of the block, and not the key the node is on at the
// moment. The miner starts the block of the first height of a term right after the block before it is imported, and signs it at once,
// while the core takes the keys of the new term (RotateKeys) only when it starts that height: if the signing came first, the block was
// signed with the key of the term before, which is not in the committee, and since the candidate block of a height is proposed again in
// every round, the chain stayed at that height (seen in `TestZBFTOracle` under load).
func (sb *Backend) sealKeyOf(height uint64) *ecdsa.PrivateKey {
	sb.keyMu.RLock()
	defer sb.keyMu.RUnlock()
	if sb.zbft.Terms() && sb.blockchain != nil {
		if k, ok := sb.termKeys[sb.stakingParams().TermOf(height)]; ok {
			return k.seal
		}
	}
	return sb.nodeKey
}

// RotateKeys switches the node to the keys of the term of the height, if it has some for it and it is not on them already. The core
// calls it when a height starts, before anything is signed at it. It reports the address of the node after the call and whether it changed.
func (sb *Backend) RotateKeys(height uint64) (common.Address, bool) {
	if !sb.zbft.Terms() {
		return sb.Address(), false
	}
	term := sb.stakingParams().TermOf(height)
	sb.keyMu.Lock()
	k, ok := sb.termKeys[term]
	if !ok {
		defer sb.keyMu.Unlock()
		return sb.address, false
	}
	addr := crypto.PubkeyToAddress(k.seal.PublicKey)
	if addr == sb.address {
		defer sb.keyMu.Unlock()
		return sb.address, false
	}
	sb.address, sb.nodeKey, sb.consensusKey = addr, k.seal, k.bls
	sb.keyMu.Unlock()
	if g, ok := sb.gossiper.(interface{ SetAddress(common.Address) }); ok {
		g.SetAddress(addr)
	}
	if r, ok := sb.router.(interface{ SetSelf(common.Address) }); ok {
		r.SetSelf(addr)
	}
	sb.logger.Info("The keys of the node are the ones of the term", "term", term, "address", addr)
	return addr, true
}

// Lottery says whether the chain has the lottery of the proposer, the expected number of winners of a round and the window in which a
// member collects the proposals of a round (core.lotteryBackend).
func (sb *Backend) Lottery() (bool, uint64, time.Duration) {
	if sb.zbft == nil || !sb.zbft.Lottery {
		return false, 0, 0
	}
	winners, windowMS := sb.zbft.LotteryParams()
	return true, winners, time.Duration(windowMS) * time.Millisecond
}

// LotteryProve is the ticket of the node for alpha: the output of the VRF of its seal key, the proof and the public key (compressed).
func (sb *Backend) LotteryProve(alpha []byte) (beta, proof, pub []byte, err error) {
	sb.keyMu.RLock()
	key := sb.nodeKey
	sb.keyMu.RUnlock()
	beta, proof, err = vrf.Prove(key, alpha)
	if err != nil {
		return nil, nil, nil, err
	}
	return beta, proof, crypto.CompressPubkey(&key.PublicKey), nil
}
