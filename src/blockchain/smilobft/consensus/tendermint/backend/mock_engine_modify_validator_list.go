package backend

import (
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"math/big"
	"sync"
	"testing"
	"time"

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

func (m *ModifyCommitteeEngine) VerifyHeader(headerChain consensus.ChainHeaderReader, header *types.Header, seal bool) error {
	chain := consensus.ToChainReader(headerChain)
	if header.Number.Uint64() < 2 {
		// skip genesis and the first block
		return m.Backend.VerifyHeader(chain, header, seal)
	}
	return nil
}

// Finalize makes the block a proposer assembles, then changes its committee (ModifyHeader) when the
// byzantine validator is the proposer: the honest validators must refuse the proposal, because the
// committee of a header is what the contract computes (consensus.ErrInconsistentCommitteeSet).
func (m *ModifyCommitteeEngine) Finalize(chain consensus.ChainReader, header *types.Header, st *state.StateDB, txs []*types.Transaction, uncles []*types.Header, receipts []*types.Receipt) (*types.Block, error) {
	// the header is changed in place by the honest Finalize: read what is needed before
	number, coinbase := header.Number.Uint64(), header.Coinbase
	block, err := m.Backend.Finalize(chain, header, st, txs, uncles, receipts)
	if err != nil {
		return nil, err
	}
	if number < 2 || coinbase != m.Backend.Address() || len(block.Header().Committee) == 0 {
		return block, nil
	}
	modified := m.Modifier.ModifyHeader(types.CopyHeader(block.Header()))
	newBlock := types.NewBlock(modified, block.Transactions(), block.Uncles(), receipts, nil)
	m.marker.markMalicious(newBlock)
	return newBlock, nil
}

type Changes struct {
	added   map[common.Address]struct{}
	removed map[common.Address]struct{}
}

func NewChanges() Changes {
	return Changes{
		added:   make(map[common.Address]struct{}),
		removed: make(map[common.Address]struct{}),
	}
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

// markedMu guards the maps of the marked blocks: the miner and the engine both write them.
var markedMu sync.Mutex

// markMalicious records a block whose committee has an added validator, or has not a removed one.
func (o changeValidator) markMalicious(block *types.Block) {
	markedMu.Lock()
	defer markedMu.Unlock()

	committee := make(map[common.Address]struct{}, len(block.Header().Committee))
	for _, member := range block.Header().Committee {
		committee[member.Address] = struct{}{}
	}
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
	additionalValidator := types.CommitteeMember{
		Address:     common.Address{3},
		VotingPower: new(big.Int).SetUint64(1),
	}
	p.added[additionalValidator.Address] = struct{}{}

	header.Committee = append(header.Committee, additionalValidator)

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
	p.removed[header.Committee[len(header.Committee)-1].Address] = struct{}{}
	header.Committee = header.Committee[:len(header.Committee)-1]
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
	maliciousValidator := types.CommitteeMember{
		Address:     common.Address{3},
		VotingPower: new(big.Int).SetUint64(1),
	}
	p.added[maliciousValidator.Address] = struct{}{}
	p.removed[header.Committee[len(header.Committee)-1].Address] = struct{}{}

	header.Committee = append(header.Committee[:len(header.Committee)-1], maliciousValidator)

	return header
}
