package backend

import (
	"math/big"
	"sync"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

type ModifyCommitteeEngine struct {
	*testing.T
	*Backend
	Modifier
	marker
}

type Modifier interface {
	ModifyHeader(header *types.Header) *types.Header
}

type marker interface {
	markMalicious(*types.Block)
}

func (m *ModifyCommitteeEngine) VerifyProposal(block *types.Block) (time.Duration, error) {
	if block.Number().Uint64() < 2 {
		// skip genesis and the first block
		return m.Backend.VerifyProposal(block)
	}

	m.marker.markMalicious(block)

	return 0, nil
}

func (m *ModifyCommitteeEngine) VerifyHeader(chain consensus.ChainHeaderReader, header *types.Header, seal bool) error {
	if header.Number.Uint64() < 2 {
		// skip genesis and the first block
		return m.Backend.VerifyHeader(chain, header, seal)
	}
	return nil
}

// Finalize is the Finalize of the engine, with the block of the byzantine proposer changed.
func (m *ModifyCommitteeEngine) Finalize(chain consensus.ChainReader, header *types.Header, st *state.StateDB, txs []*types.Transaction, uncles []*types.Header, receipts []*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, error) {
	block, _, err := m.FinalizeAndAssemble(chain, header, st, txs, uncles, &receipts, withdrawals)
	return block, err
}

// FinalizeAndAssemble makes the block a proposer assembles, then changes it (ModifyHeader) when the byzantine
// validator is the proposer: the honest validators must refuse the proposal. (The miner calls it through
// consensus.EpochEngine.)
func (m *ModifyCommitteeEngine) FinalizeAndAssemble(chain consensus.ChainReader, header *types.Header, st *state.StateDB, txs []*types.Transaction, uncles []*types.Header, receipts *[]*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, *types.ContractsConfig, error) {
	// the header is changed in place by the honest Finalize: read what is needed before
	number, coinbase := header.Number.Uint64(), header.Coinbase
	// create a normal block and check for errors
	block, contractsConfig, err := m.Backend.FinalizeAndAssemble(chain, header, st, txs, uncles, receipts, withdrawals)
	if err != nil {
		// The miner of a node which the test stops can still be at work when its chain is closed: the error is
		// logged, a proposer which cannot finalize makes no block and the test fails for the blocks it lacks.
		m.T.Log("m.core.Finalize returned error:", err)
		return nil, nil, err
	}
	if number < 2 || coinbase != m.Backend.Address() {
		// skip genesis and the first block, or a proposer which is not the malicious validator
		return block, contractsConfig, nil
	}

	modified := types.CopyHeader(block.Header())
	if modified.Epoch == nil {
		// The committee is in the header of the last block of an epoch only (Autonity 1.1.1): the byzantine proposer
		// puts the epoch it should not have in the others, with the committee which the chain has for the height.
		info, err := chain.EpochByHeight(number)
		if err != nil {
			m.T.Error("cannot read the epoch of the byzantine block:", err)
			return block, contractsConfig, nil
		}
		modified.Epoch = info.Epoch.Copy()
	}
	modified = m.Modifier.ModifyHeader(modified)
	if err := modified.Epoch.Committee.Enrich(); err != nil {
		m.T.Error("cannot enrich the changed committee:", err)
	}
	// the header is kept as it is: types.NewBlock would compute the receipts and uncle hashes again
	newBlock := types.NewBlockWithHeader(modified).WithBody(*block.Body())
	m.marker.markMalicious(newBlock)
	return newBlock, contractsConfig, nil
}

type Changes struct {
	added   map[common.Address]struct{}
	removed map[common.Address]struct{}
	// mu guards the two maps above and those of the blocks which markMalicious fills: the miner and the core of the byzantine
	// node write them, and the test reads them while the node still runs
	mu *sync.Mutex
}

func NewChanges() Changes {
	return Changes{
		added:   make(map[common.Address]struct{}),
		removed: make(map[common.Address]struct{}),
		mu:      new(sync.Mutex),
	}
}

// Read calls f while no node writes down a byzantine block.
func (c Changes) Read(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

type changeValidator struct {
	blocksFromRemoved map[common.Hash]uint64
	blocksFromAdded   map[common.Hash]uint64
	brokenValidators  Changes
}

func newChangeValidator(blocksFromRemoved map[common.Hash]uint64, blocksFromAdded map[common.Hash]uint64, changedValidators Changes) changeValidator {
	return changeValidator{
		blocksFromRemoved: blocksFromRemoved,
		blocksFromAdded:   blocksFromAdded,
		brokenValidators:  changedValidators,
	}
}

// markMalicious records a block whose committee has an added validator, or has not a removed one.
func (o changeValidator) markMalicious(block *types.Block) {
	epoch := block.Header().Epoch
	if epoch == nil || epoch.Committee == nil {
		return
	}
	committee := make(map[common.Address]struct{}, len(epoch.Committee.Members))
	for _, member := range epoch.Committee.Members {
		committee[member.Address] = struct{}{}
	}
	o.brokenValidators.mu.Lock()
	defer o.brokenValidators.mu.Unlock()
	for address := range o.brokenValidators.added {
		if _, ok := committee[address]; ok {
			o.blocksFromAdded[block.Hash()] = block.Number().Uint64()
		}
	}
	for address := range o.brokenValidators.removed {
		if _, ok := committee[address]; !ok {
			o.blocksFromRemoved[block.Hash()] = block.Number().Uint64()
		}
	}
}

// newMember is a member with a valid consensus key which is not in the committee.
func newMember() types.CommitteeMember {
	key, err := blst.RandKey()
	if err != nil {
		panic(err)
	}
	return types.CommitteeMember{
		Address:           common.Address{3},
		VotingPower:       new(big.Int).SetUint64(1),
		ConsensusKeyBytes: key.PublicKey().Marshal(),
	}
}

type addValidator Changes

func NewAddValidator(t *testing.T, engine consensus.Engine, changedValidators Changes, blocksFromRemoved, blocksFromAdded map[common.Hash]uint64) *ModifyCommitteeEngine {
	basicEngine, ok := engine.(*Backend)
	if !ok {
		panic("*Backend type is expected")
	}
	return &ModifyCommitteeEngine{
		T:        t,
		Backend:  basicEngine,
		Modifier: addValidator(changedValidators),
		marker:   newChangeValidator(blocksFromRemoved, blocksFromAdded, changedValidators),
	}
}

func (p addValidator) ModifyHeader(header *types.Header) *types.Header {
	additionalValidator := newMember()
	p.mu.Lock()
	p.added[additionalValidator.Address] = struct{}{}
	p.mu.Unlock()
	header.Epoch.Committee.Members = append(header.Epoch.Committee.Members, additionalValidator)
	return header
}

type removeValidator Changes

func NewRemoveValidator(t *testing.T, engine consensus.Engine, changedValidators Changes, blocksFromRemoved, blocksFromAdded map[common.Hash]uint64) *ModifyCommitteeEngine {
	basicEngine, ok := engine.(*Backend)
	if !ok {
		panic("*Backend type is expected")
	}
	return &ModifyCommitteeEngine{
		T:        t,
		Backend:  basicEngine,
		Modifier: removeValidator(changedValidators),
		marker:   newChangeValidator(blocksFromRemoved, blocksFromAdded, changedValidators),
	}
}

func (p removeValidator) ModifyHeader(header *types.Header) *types.Header {
	members := header.Epoch.Committee.Members
	p.mu.Lock()
	p.removed[members[0].Address] = struct{}{}
	p.mu.Unlock()
	header.Epoch.Committee.Members = members[1:]
	return header
}

type replaceValidator Changes

func NewReplaceValidator(t *testing.T, engine consensus.Engine, changedValidators Changes, blocksFromRemoved, blocksFromAdded map[common.Hash]uint64) *ModifyCommitteeEngine {
	basicEngine, ok := engine.(*Backend)
	if !ok {
		panic("*Backend type is expected")
	}
	return &ModifyCommitteeEngine{
		T:        t,
		Backend:  basicEngine,
		Modifier: replaceValidator(changedValidators),
		marker:   newChangeValidator(blocksFromRemoved, blocksFromAdded, changedValidators),
	}
}

func (p replaceValidator) ModifyHeader(header *types.Header) *types.Header {
	maliciousValidator := newMember()
	p.mu.Lock()
	p.added[maliciousValidator.Address] = struct{}{}
	p.mu.Unlock()
	header.Epoch.Committee.Members[0] = maliciousValidator
	return header
}
