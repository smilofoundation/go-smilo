package backends

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	ethereum "go-smilo/src/blockchain/smilobft"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/filters"
	"go-smilo/src/blockchain/smilobft/ethdb"
)

// InternalBackend implements the contract.Backend interface to interact with the
// protocol contracts. This is used internaly by the accountability module.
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
				events:     filters.NewEventSystem(&filterBackend{db, blockchain}, false),
				config:     blockchain.Config(),
			}, txSender}
		return backend
	}
}

// SuggestGasTipCap doesn't provide any tips with accountability.
func (b *InternalBackend) SuggestGasTipCap(_ context.Context) (*big.Int, error) {
	return big.NewInt(0), nil
}

// PendingCodeAt is used for gas estimation but it really doesn't matter, we can use the current state
func (b *InternalBackend) PendingCodeAt(ctx context.Context, contract common.Address) ([]byte, error) {
	return b.CodeAt(ctx, contract, nil)
}

func (b *InternalBackend) EstimateGas(ctx context.Context, call ethereum.CallMsg) (uint64, error) {
	// very hacky but that will avoid us further complications
	b.SimulatedBackend.pendingBlock = b.blockchain.CurrentBlock()
	b.SimulatedBackend.pendingState, _, _ = b.blockchain.State() // the public state: the protocol contracts are public
	return b.SimulatedBackend.EstimateGas(ctx, call)
}

func (b *InternalBackend) SendTransaction(_ context.Context, tx *types.Transaction, _ bind.PrivateTxArgs) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return (*b.TxSender)(tx)
}
