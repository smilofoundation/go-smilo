package backend

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
	"go-smilo/src/blockchain/smilobft/trie"

	"github.com/ethereum/go-ethereum/event"
	"github.com/ethereum/go-ethereum/log"
)

const (
	inmemorySnapshots = 128 // Number of recent vote snapshots to keep in memory
	inmemoryPeers     = 150
	inmemoryMessages  = 8192
)

// ErrStartedEngine is returned if the engine is already started
var ErrStartedEngine = errors.New("started engine")

var (
	// errInvalidProposal is returned when a prposal is malformed.
	//errInvalidProposal = errors.New("invalid proposal")
	// errUnknownBlock is returned when the list of committee is requested for a block
	// that is not part of the local blockchain.
	errUnknownBlock = errors.New("unknown block")
	// errUnauthorized is returned if a header is signed by a non authorized entity.
	errUnauthorized = errors.New("unauthorized")
	// errInvalidCoindbase is returned if the signer is not the coinbase address,
	errInvalidCoinbase = errors.New("invalid coinbase")
	// errInvalidDifficulty is returned if the difficulty of a block is not 1
	errInvalidDifficulty = errors.New("invalid difficulty")
	// errInvalidMixDigest is returned if a block's mix digest is not BFT digest.
	errInvalidMixDigest = errors.New("invalid BFT mix digest")
	// errInvalidNonce is returned if a block's nonce is invalid
	errInvalidNonce = errors.New("invalid nonce")
	// errInvalidUncleHash is returned if a block contains an non-empty uncle list.
	errInvalidUncleHash = errors.New("non empty uncle hash")
	// errInvalidTimestamp is returned if the timestamp of a block is lower than the previous block's timestamp + the minimum block period.
	errInvalidTimestamp = errors.New("invalid timestamp")
	// errInvalidRound is returned if the round exceed maximum round number.
	errInvalidRound = errors.New("invalid round")
)
var (
	defaultDifficulty             = big.NewInt(1)
	allowedFutureBlockTimeSeconds = int64(1)
	nilUncleHash                  = types.CalcUncleHash(nil) // Always Keccak256(RLP([])) as uncles are meaningless outside of PoW.
	emptyNonce                    = types.BlockNonce{}
	now                           = time.Now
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
	return sb.verifyHeader(chain, header, parent)
}

// verifyHeader checks whether a header conforms to the consensus rules. It
// expects the parent header to be provided unless header is the genesis
// header.
func (sb *Backend) verifyHeader(chain consensus.ChainHeaderReader, header, parent *types.Header) error {
	if header.Number == nil {
		return errUnknownBlock
	}
	if header.Round > constants.MaxRound {
		return errInvalidRound
	}
	// Don't waste time checking blocks from the future

	if header.Time > uint64(now().Unix()+allowedFutureBlockTimeSeconds) {
		return consensus.ErrFutureBlock
	}

	// Ensure that the coinbase is valid
	if header.Nonce != emptyNonce {
		return errInvalidNonce
	}
	// Ensure that the mix digest is zero as we don't have fork protection currently
	if header.MixDigest != types.TendermintDigest {
		return errInvalidMixDigest
	}
	// Ensure that the block doesn't contain any uncles which are meaningless in BFT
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
	// Autonity runs with London from genesis. go-smilo has London off in every network (SmiloPay pays the
	// gas), so the EIP-1559 attributes are checked only where a chain config turns the fork on.
	// minbasefee is only checked when processing a proposal.
	if chain.Config().IsLondon(header.Number) {
		if err := misc.VerifyEip1559Header(chain.Config(), parent, header); err != nil {
			return err
		}
	}

	// If this is the genesis block there is no further verification to be
	// done.
	if header.IsGenesis() {
		return nil
	}
	// We expect the parent to be non nil when header is not the genesis header.
	if parent == nil {
		return errUnknownBlock
	}
	return sb.verifyHeaderAgainstParent(header, parent)
}

// verifyHeaderAgainstParent verifies that the given header is valid with respect to its parent.
func (sb *Backend) verifyHeaderAgainstParent(header, parent *types.Header) error {
	if parent.Number.Uint64() != header.Number.Uint64()-1 || parent.Hash() != header.ParentHash {
		return consensus.ErrUnknownAncestor
	}
	// Ensure that the block's timestamp isn't too close to it's parent
	if parent.Time+1 > header.Time { // Todo : fetch block period from contract
		return errInvalidTimestamp
	}
	if err := sb.verifySigner(header, parent); err != nil {
		return err
	}

	return sb.verifyCommittedSeals(header, parent)
}

// VerifyHeaders is similar to VerifyHeader, but verifies a batch of headers
// concurrently. The method returns a quit channel to abort the operations and
// a results channel to retrieve the async verifications (the order is that of
// the input slice).
func (sb *Backend) VerifyHeaders(headerChain consensus.ChainHeaderReader, headers []*types.Header, seals []bool) (chan<- struct{}, <-chan error) {
	chain := consensus.ToChainReader(headerChain)
	abort := make(chan struct{}, 1)
	results := make(chan error, len(headers))
	go func() {
		for i, header := range headers {
			var parent *types.Header
			switch {
			case i > 0:
				parent = headers[i-1]
			case i == 0:
				parent = chain.GetHeaderByHash(header.ParentHash)
			}
			err := sb.verifyHeader(chain, header, parent)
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
func (sb *Backend) verifySigner(header, parent *types.Header) error {
	// resolve the authorization key and check against signers
	signer, err := types.ECRecover(header)
	if err != nil {
		return err
	}
	if header.Coinbase != signer {
		return errInvalidCoinbase
	}
	// Signer should be in the validator set of previous block's extraData.
	if parent.CommitteeMember(signer) != nil {
		return nil
	}
	return errUnauthorized
}

// verifyCommittedSeals validates that the committed seals for header come from
// committee members and that the voting power of the committed seals constitutes
// a quorum.
func (sb *Backend) verifyCommittedSeals(header, parent *types.Header) error {
	// The length of Committed seals should be larger than 0
	if len(header.CommittedSeals) == 0 {
		return types.ErrEmptyCommittedSeals
	}

	// Setup map to track votes made by committee members
	votes := make(map[common.Address]int, len(parent.Committee))

	// Calculate total voting power
	committeeVotingPower := new(big.Int)
	for _, member := range parent.Committee {
		committeeVotingPower.Add(committeeVotingPower, member.VotingPower)
	}

	// Total Voting power for this block
	power := new(big.Int)
	// The data that was signed over for this block
	headerSeal := message.PrepareCommittedSeal(header.Hash(), int64(header.Round), header.Number)

	// 1. Get committed seals from current header
	for _, signedSeal := range header.CommittedSeals {
		// 2. Get the address from signature
		addr, err := tendermint.SigToAddr(headerSeal, signedSeal)
		if err != nil {
			sb.logger.Error("not a valid address", "err", err)
			return types.ErrInvalidSignature
		}

		member := parent.CommitteeMember(addr)
		if member == nil {
			sb.logger.Error(fmt.Sprintf("block had seal from non committee member %q", addr))
			return types.ErrInvalidCommittedSeals
		}

		votes[member.Address]++
		if votes[member.Address] > 1 {
			sb.logger.Error(fmt.Sprintf("committee member %q had multiple seals on block", addr))
			return types.ErrInvalidCommittedSeals
		}
		power.Add(power, member.VotingPower)
	}

	// We need at least a quorum for the block to be considered valid
	if power.Cmp(bft.Quorum(committeeVotingPower)) < 0 {
		return types.ErrInvalidCommittedSeals
	}

	return nil
}

// Prepare initializes the consensus fields of a block header according to the
// rules of a particular engine. The changes are executed inline.
func (sb *Backend) Prepare(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	chain := consensus.ToChainReader(headerChain)
	// unused fields, force to set to empty
	header.Coinbase = sb.Address()
	header.Nonce = emptyNonce
	header.MixDigest = types.TendermintDigest

	// copy the parent extra data as the header extra data
	number := header.Number.Uint64()
	parent := chain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	// use the same difficulty for all blocks
	header.Difficulty = defaultDifficulty

	// set header's timestamp
	// todo: block period from contract
	header.Time = new(big.Int).Add(big.NewInt(int64(parent.Time)), new(big.Int).SetUint64(1)).Uint64()
	if int64(header.Time) < time.Now().Unix() {
		header.Time = uint64(time.Now().Unix())
	}
	return nil
}

// Finalize runs any post-transaction state modifications (e.g. block rewards)
// and assembles the final block.
//
// Note, the block header and state database might be updated to reflect any
// consensus rules that happen at finalization (e.g. block rewards).
func (sb *Backend) Finalize(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction, uncles []*types.Header, receipts []*types.Receipt) (*types.Block, error) {
	if sb.blockchain == nil {
		sb.blockchain = chain.(*core.BlockChain) // in the case of Finalize() called before the engine start()
	}

	committeeSet, _, err := sb.AutonityContractFinalize(header, chain, state, txs, receipts)
	if err != nil {
		sb.logger.Error("AutonityContractFinalize", "err", err.Error())
		return nil, err
	}

	//receipts = append(receipts, receipt)

	header.Root = state.IntermediateRoot(chain.Config().IsEIP158(header.Number))

	// drop uncles
	header.UncleHash = nilUncleHash

	// add committee to extraData's committee section
	header.Committee = committeeSet
	// Assemble and return the final block for sealing
	return types.NewBlock(header, txs, nil, receipts, new(trie.Trie)), nil
}

// AutonityContractFinalize runs the Autonity Contract finalize function, which was deployed
// in the genesis block. It returns the committee field containing the list of committee
// members allowed to participate in consensus for the next block.
func (sb *Backend) AutonityContractFinalize(header *types.Header, chain consensus.ChainReader, state *state.StateDB,
	txs []*types.Transaction, receipts []*types.Receipt) (types.Committee, *types.Receipt, error) {
	sb.contractsMu.Lock()
	defer sb.contractsMu.Unlock()

	committeeSet, receipt, err := sb.blockchain.ProtocolContracts().FinalizeAndGetCommittee(header, state)
	if err != nil {
		sb.logger.Error("Autonity Contract finalize", "err", err)
		return nil, nil, err
	}
	return committeeSet, receipt, nil
}

// Seal generates a new block for the given input block with the local miner's
// seal place on top.
func (sb *Backend) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	sb.coreMu.RLock()
	isStarted := sb.coreStarted
	sb.coreMu.RUnlock()
	if !isStarted {
		return nil, ErrStoppedEngine
	}
	// update the block header and signature and propose the block to core engine
	header := block.Header()
	parent := chain.GetHeader(header.ParentHash, header.Number.Uint64()-1)
	if parent == nil {
		sb.logger.Error("Error ancestor")
		return nil, consensus.ErrUnknownAncestor
	}
	nodeAddress := sb.Address()
	if parent.CommitteeMember(nodeAddress) == nil {
		sb.logger.Error("error validator errUnauthorized", "addr", sb.address)
		return nil, errUnauthorized
	}

	block, err := sb.AddSeal(block)
	if err != nil {
		sb.logger.Error("seal error updateBlock", "err", err.Error())
		return nil, err
	}

	// wait for the timestamp of header, use this to adjust the block period
	delay := time.Unix(int64(block.Header().Time), 0).Sub(now())
	select {
	case <-time.After(delay):
	case <-stop:
		log.Debug("Seal, Bail out <-stop")
		return nil, nil
	}

	//log.Debug("will crash ?? ", "sb.config.MinBlocksEmptyMining", sb.config.MinBlocksEmptyMining)
	//log.Debug("will crash ?? ", "block.Number()", block.Number())
	//log.Trace("If we're mining, but nothing is being processed, wake on new transactions ? ", "MinBlocksEmptyMining", sb.config.MinBlocksEmptyMining, "BlockNum", block.Number(), "BlockNum Cmp MinBlocksMining", block.Number().Cmp(sb.config.MinBlocksEmptyMining))
	//if len(block.Transactions()) == 0 && block.Number().Cmp(sb.config.MinBlocksEmptyMining) >= 0 {
	//	log.Debug("Seal, Bail out errWaitTransactions")
	//	return nil, errWaitTransactions
	//}

	// get the proposed block hash and clear it if the seal() is completed.
	sb.sealMu.Lock()
	sb.proposedBlockHash = block.Hash()
	sb.logger.Debug("get the proposed block hash and clear it if the seal() is completed ", "hash", sb.proposedBlockHash)
	clear := func() {
		sb.proposedBlockHash = common.Hash{}
		sb.sealMu.Unlock()
	}
	defer clear()

	// post block into BFT engine
	sb.Post(events.NewCandidateBlockEvent{
		NewCandidateBlock: *block,
	})

	for {
		select {
		case result, ok := <-sb.commitCh:
			if !ok {
				// the engine was restarted
				return nil, nil
			}
			sb.logger.Debug("Seal, got back the committed block from commitChBlock")
			// if the block hash and the hash from channel are the same,
			// return the result. Otherwise, keep waiting the next hash.
			if result != nil && block.Hash() == result.Hash() {
				log.Debug("Seal, lock hash and the hash from channel are the same. return result", "block.Hash", block.Hash(), "result.Hash", result.Hash(), "result", result.String())
				return result, nil
			} else {
				log.Error("Seal, lock hash and the hash from channel NOT the same. Keep waiting the next hash.", "block.Hash", block.Hash(), "result.Hash", result.Hash())
			}
		case <-stop:
			log.Error("Seal, Bail out for, select, <-stop")
			return nil, nil
		}
	}

}

//func (sb *Backend) setResultChan(results chan *types.Block) {
//	sb.coreMu.Lock()
//	defer sb.coreMu.Unlock()
//
//	sb.commitCh = results
//}

func (sb *Backend) sendResultChan(block *types.Block) {
	sb.coreMu.Lock()
	defer sb.coreMu.Unlock()

	sb.commitCh <- block
}

func (sb *Backend) isResultChanNil() bool {
	sb.coreMu.RLock()
	defer sb.coreMu.RUnlock()

	return sb.commitCh == nil
}

// CalcDifficulty is the difficulty adjustment algorithm. It returns the difficulty
// that a new block should have based on the previous blocks in the blockchain and the
// current signer.
func (sb *Backend) CalcDifficulty(headerChain consensus.ChainHeaderReader, time uint64, parent *types.Header) *big.Int {
	return defaultDifficulty
}

func (sb *Backend) SetProposedBlockHash(hash common.Hash) {
	sb.proposedBlockHash = hash
}

// AddSeal update timestamp and signature of the block based on its number of transactions
func (sb *Backend) AddSeal(block *types.Block) (*types.Block, error) {
	header := block.Header()
	hashData := types.SigHash(header)
	signature, err := crypto.Sign(hashData[:], sb.privateKey)
	if err != nil {
		return nil, err
	}
	if err := types.WriteSeal(header, signature); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// APIs returns the RPC APIs this consensus engine provides.
func (sb *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	chain := consensus.ToChainReader(headerChain)
	return []rpc.API{{
		Namespace: "tendermint",
		Version:   "1.0",
		Service:   &API{chain: chain, tendermint: sb, getCommittee: getCommittee},
		Public:    true,
	}}
}

// getCommittee retrieves the committee for the given header.
func getCommittee(header *types.Header, chain consensus.ChainReader) (types.Committee, error) {
	parent := chain.GetHeaderByHash(header.ParentHash)
	if parent == nil {
		return nil, errUnknownBlock
	}
	return parent.Committee, nil
}

// Start implements consensus.tendermint.Start
func (sb *Backend) Start(_ context.Context, chain consensus.ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error {
	// the mutex along with coreStarted should prevent double start
	sb.coreMu.Lock()
	defer sb.coreMu.Unlock()
	if sb.coreStarted {
		return ErrStartedEngine
	}
	sb.stopped = make(chan struct{})
	sb.UpdateStopChannel(sb.stopped)
	// clear previous data
	sb.proposedBlockHash = common.Hash{}
	if sb.commitCh != nil {
		close(sb.commitCh)
	}
	sb.commitCh = make(chan *types.Block, 1)

	sb.blockchain = chain.(*core.BlockChain) // in the case of Finalize() called before the engine start()
	sb.currentBlock = currentBlock
	sb.hasBadBlock = hasBadBlock

	// the validators which the accountability contract jailed or slashed are tracked from now on
	sb.wg.Add(1)
	go sb.faultyValidatorsWatcher(context.Background())

	sb.core.Start(context.Background(), sb.blockchain.ProtocolContracts())

	sb.coreStarted = true
	return nil
}

// faultyValidatorsWatcher keeps the list of the jailed validators of the engine: a validator is jailed when
// the accountability contract has a fault proof against it, until the block it is released at after its
// slashing (Autonity 0.12.0). The engine drops the consensus messages of a jailed validator.
func (sb *Backend) faultyValidatorsWatcher(ctx context.Context) {
	var subscriptions event.SubscriptionScope
	newFaultProofCh := make(chan *autonity.AccountabilityNewFaultProof)
	slashingEventCh := make(chan *autonity.AccountabilitySlashingEvent)
	chainHeadCh := make(chan core.ChainHeadEvent)

	if sb.blockchain.ProtocolContracts().Accountability == nil {
		// no backend to read the events of the accountability contract from
		sb.wg.Done()
		return
	}
	subNewFaultProofs, err := sb.blockchain.ProtocolContracts().WatchNewFaultProof(nil, newFaultProofCh, nil)
	if err != nil {
		sb.logger.Error("Could not watch the fault proofs of the accountability contract", "err", err)
		sb.wg.Done()
		return
	}
	subSlashingEvent, err := sb.blockchain.ProtocolContracts().WatchSlashingEvent(nil, slashingEventCh)
	if err != nil {
		sb.logger.Error("Could not watch the slashing events of the accountability contract", "err", err)
		subNewFaultProofs.Unsubscribe()
		sb.wg.Done()
		return
	}
	subChainHead := sb.blockchain.SubscribeChainHeadEvent(chainHeadCh)
	subscriptions.Track(subNewFaultProofs)
	subscriptions.Track(subSlashingEvent)
	subscriptions.Track(subChainHead)

	defer func() {
		subscriptions.Close()
		sb.wg.Done()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-subNewFaultProofs.Err():
			return
		case <-sb.stopped:
			return
		case ev := <-newFaultProofCh:
			// a fault proof against our own node has been finalized on-chain
			// we cannot do anything about it now, let's just write a summary for the validator operator
			if ev.Offender == sb.address {
				event, err := sb.blockchain.ProtocolContracts().Events(nil, ev.Id)
				if err != nil {
					// this should never happen
					sb.logger.Crit("Can't retrieve accountability event", "id", ev.Id)
				}
				eventType := autonity.AccountabilityEventType(event.EventType).String()
				rule := autonity.Rule(event.Rule).String()
				explanation := autonity.Rule(event.Rule).Explanation()
				sb.logger.Warn("Your validator has been found guilty of consensus misbehaviour", "address", event.Offender, "event id", ev.Id.Uint64(), "event type", eventType, "rule", rule, "block", event.Block.Uint64(), "epoch", event.Epoch.Uint64(), "faulty message hash", common.BigToHash(event.MessageHash))
				sb.logger.Warn(explanation)
			}
			sb.jailedLock.Lock()
			// a 0 value means that the validator is in a perpetual jailed state
			// which should only be temporary until it gets updated at the next
			// slashing event.
			sb.jailed[ev.Offender] = 0
			sb.jailedLock.Unlock()
		case ev := <-slashingEventCh:
			// local node got slashed, print out information about the slashing that can be correlated with the information about the fault proof above.
			if ev.Validator == sb.address {
				sb.logger.Warn("Your validator has been slashed", "amount", ev.Amount.Uint64(), "jail release block", ev.ReleaseBlock.Uint64(), "jailbound", ev.IsJailbound, "event id", ev.EventId.Uint64())
			}
			sb.jailedLock.Lock()
			if ev.IsJailbound {
				// the validator is jailed permanently, won't be able to enter committee and
				// his messages will be discarded at validation, no need to keep track
				delete(sb.jailed, ev.Validator)
			} else {
				sb.jailed[ev.Validator] = ev.ReleaseBlock.Uint64()
			}
			sb.jailedLock.Unlock()
		case ev := <-chainHeadCh:
			sb.updateJailed(ev.Block)
		}
	}
}

// updateJailed follows the jailed validators with the state of the chain. The slashing of a validator happens when the
// accountability contract finalizes the block at the end of an epoch, and a go-smilo block has no receipt for the
// finalization: its SlashingEvent is in no log. So the release block is read from the contract at each head.
func (sb *Backend) updateJailed(head *types.Block) {
	sb.jailedLock.Lock()
	defer sb.jailedLock.Unlock()
	if len(sb.jailed) == 0 {
		return
	}
	statedb, _, err := sb.blockchain.StateAt(head.Root())
	if err != nil {
		sb.logger.Error("Could not read the state to update the jailed validators", "err", err)
		return
	}
	const jailedState = 2 // active, paused, jailed
	for address, release := range sb.jailed {
		validator, err := sb.blockchain.ProtocolContracts().Validator(statedb, head.Header(), address)
		if err != nil {
			sb.logger.Error("Could not read a jailed validator", "address", address, "err", err)
			continue
		}
		switch {
		case validator.State == jailedState && validator.JailReleaseBlock != nil && validator.JailReleaseBlock.Sign() > 0:
			// slashed: it is jailed until that block
			sb.jailed[address] = validator.JailReleaseBlock.Uint64()
		case release != 0 && release < head.NumberU64():
			delete(sb.jailed, address)
		}
	}
}

// IsJailed tells if the validator is jailed.
func (sb *Backend) IsJailed(address common.Address) bool {
	sb.jailedLock.RLock()
	defer sb.jailedLock.RUnlock()
	_, ok := sb.jailed[address]
	return ok
}

// Stop implements consensus.tendermint.Stop
func (sb *Backend) Stop() error {
	// the mutex along with coreStarted should prevent double stop
	sb.coreMu.Lock()
	if !sb.coreStarted {
		sb.coreMu.Unlock()
		return ErrStoppedEngine
	}
	sb.coreStarted = false
	sb.coreMu.Unlock()
	// We need to make sure we close sb.stopped before calling sb.core.Stop
	// otherwise we can end up with a deadlock where sb.core.Stop is waiting
	// for a routine to return from calling sb.AskSync but sb.AskSync will
	// never return because we did not close sb.stopped.
	close(sb.stopped)

	// Stop Tendermint. Not under coreMu: this waits for the core goroutines, which
	// may be calling back into the backend.
	sb.core.Stop()
	sb.wg.Wait()
	return nil
}

func (sb *Backend) SealHash(header *types.Header) common.Hash {
	return types.SigHash(header)
}

func (sb *Backend) SetBlockchain(bc *core.BlockChain) {
	sb.blockchain = bc
	sb.currentBlock = bc.CurrentBlock
	sb.hasBadBlock = bc.HasBadBlock
}

// Protocol implements consensus.Engine.Protocol
func (sb *Backend) ProtocolOld() consensus.Protocol {
	return consensus.TendermintProtocol
}
