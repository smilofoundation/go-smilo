package miner

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// resolvePending gives the transactions behind the lazy handles of the pool. A transaction which the pool
// evicted since, and all the ones of the same account after it (their nonces would have a gap), are left out.
func resolvePending(pending map[common.Address][]*txpool.LazyTransaction) map[common.Address][]*types.Transaction {
	txs := make(map[common.Address][]*types.Transaction, len(pending))
	for addr, lazies := range pending {
		list := make([]*types.Transaction, 0, len(lazies))
		for _, ltx := range lazies {
			tx := ltx.Resolve()
			if tx == nil {
				log.Warn("Ignoring evicted transaction")
				break
			}
			list = append(list, tx)
		}
		if len(list) > 0 {
			txs[addr] = list
		}
	}
	return txs
}

// setCancunFields gives the header of a block of the Cancun fork its fields (EIP-4844 and EIP-4788); a header of
// an earlier fork has none of them. The chains of go-smilo have no beacon chain: the beacon root is the one the
// engine gives (the zero hash for the BFT engines), the blob gas follows the parent.
func setCancunFields(config *params.ChainConfig, header, parent *types.Header, beaconRoot *common.Hash) {
	if !config.IsCancun(header.Number, header.Time) {
		return
	}
	var excessBlobGas uint64
	if config.IsCancun(parent.Number, parent.Time) && parent.ExcessBlobGas != nil && parent.BlobGasUsed != nil {
		excessBlobGas = eip4844.CalcExcessBlobGas(config, parent, header.Time)
	}
	header.BlobGasUsed = new(uint64)
	header.ExcessBlobGas = &excessBlobGas
	if beaconRoot == nil {
		beaconRoot = new(common.Hash)
	}
	header.ParentBeaconRoot = beaconRoot
}

// processBeaconRoot runs the system call of EIP-4788 which stores the parent beacon root of the header, at the
// start of the block.
func processBeaconRoot(chain *core.BlockChain, config *params.ChainConfig, header *types.Header, statedb *state.StateDB) {
	if header.ParentBeaconRoot == nil {
		return
	}
	context := core.NewEVMBlockContext(header, chain, nil)
	vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, config, vm.Config{})
	core.ProcessBeaconBlockRoot(*header.ParentBeaconRoot, vmenv, statedb)
}

// processParentBlockHash runs the system call of EIP-2935 which stores the hash of the parent in the history
// storage contract, at the start of a block of the Prague fork.
func processParentBlockHash(chain *core.BlockChain, config *params.ChainConfig, header *types.Header, statedb *state.StateDB) {
	if !config.IsPrague(header.Number, header.Time) {
		return
	}
	context := core.NewEVMBlockContext(header, chain, nil)
	vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, config, vm.Config{})
	core.ProcessParentBlockHash(header.ParentHash, vmenv, statedb)
}

// setRequests runs the system calls which end a block of the Prague fork (EIP-6110, EIP-7002, EIP-7251) on the
// public state and sets the requests hash (EIP-7685) of the header, it gives the requests: it has to be done before the block is
// finalized, the finalization commits to the state and to the header.
func setRequests(chain *core.BlockChain, config *params.ChainConfig, header *types.Header, statedb *state.StateDB, receipts []*types.Receipt) ([][]byte, error) {
	if !config.IsPrague(header.Number, header.Time) {
		return nil, nil
	}
	var logs []*types.Log
	for _, receipt := range receipts {
		logs = append(logs, receipt.Logs...)
	}
	context := core.NewEVMBlockContext(header, chain, nil)
	vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, config, vm.Config{})
	requests, err := core.ProcessRequests(config, vmenv, statedb, logs)
	if err != nil {
		return nil, err
	}
	hash := types.CalcRequestsHash(requests)
	header.RequestsHash = &hash
	return requests, nil
}
