package core

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// defaultEVMProvider gives the protocol contracts a new EVM (see GetDefaultEVM)
type defaultEVMProvider struct {
	bc *BlockChain
}

func (p *defaultEVMProvider) EVM(header *types.Header, origin common.Address, statedb *state.StateDB) *vm.EVM {
	coinbase, _ := types.Ecrecover(header)
	evmContext := vm.BlockContext{
		CanTransfer: CanTransfer,
		Transfer:    Transfer,
		GetHash:     GetHashFn(header, p.bc),
		Coinbase:    coinbase,
		BlockNumber: header.Number,
		Time:        new(big.Int).SetUint64(header.Time),
		GasLimit:    header.GasLimit,
		Difficulty:  header.Difficulty,
	}
	txContext := vm.TxContext{
		Origin:   origin,
		GasPrice: new(big.Int).SetUint64(0x0),
	}
	vmConfig := *p.bc.GetVMConfig()
	evm := vm.NewEVM(evmContext, txContext, statedb, statedb, p.bc.Config(), vmConfig)
	return evm
}
