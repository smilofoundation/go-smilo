package backends

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	ethereum "go-smilo/src/blockchain/smilobft"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/filters"
	"go-smilo/src/blockchain/smilobft/ethdb"
)

// InternalBackend implements the contract.Backend interface to interact with the
// protocol contracts. This is used internally by the accountability module and by the autonity cache.
type InternalBackend struct {
	SimulatedBackend
	TxSender *func(signedTx *types.Transaction) error
}

func NewInternalBackend(txSender *func(signedTx *types.Transaction) error) func(*core.BlockChain, ethdb.Database) bind.ContractBackend {
	return func(blockchain *core.BlockChain, db ethdb.Database) bind.ContractBackend {
		backend := &InternalBackend{
			SimulatedBackend{
				database:   db,
				blockchain: blockchain,
				config:     blockchain.Config(),
			}, txSender}
		filterBackend := &filterBackend{db, blockchain, &backend.SimulatedBackend}
		filterSystem := filters.NewFilterSystem(filterBackend, filters.Config{})
		backend.SimulatedBackend.events = filters.NewEventSystem(filterSystem, false)
		return backend
	}
}

// PendingCodeAt is used for gas estimation but it really doesn't matter, we can use the current state
func (b *InternalBackend) PendingCodeAt(ctx context.Context, contract common.Address) ([]byte, error) {
	return b.CodeAt(ctx, contract, nil)
}

func (b *InternalBackend) EstimateGas(ctx context.Context, call ethereum.CallMsg) (uint64, error) {
	// Increase the current block number by 1, we want to simulate the tx as if it will be included in the next block
	// Otherwise precompiles which check blockNumber timing conditions (e.g. accusation verifier) might wrongly fail
	// NOTE: Theoretically also header.GasLimit should be changed since GasLimit adapts
	// based on parent GasLimit and desired GasCeil. However it is not a big deal.
	block := types.NewBlockWithHeader(b.blockchain.CurrentHeader())
	height := block.Number().Add(block.Number(), common.Big1)
	block.SetHeaderNumber(height)

	// very hacky but that will avoid us further complications
	b.SimulatedBackend.pendingBlock = block
	b.SimulatedBackend.pendingState, _, _ = b.blockchain.State() // the public state: the protocol contracts are public

	return b.SimulatedBackend.EstimateGas(ctx, call)
}

func (b *InternalBackend) SendTransaction(_ context.Context, tx *types.Transaction, _ bind.PrivateTxArgs) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return (*b.TxSender)(tx)
}
