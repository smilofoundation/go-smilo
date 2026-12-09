package core

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// defaultEVMProvider gives the protocol contracts a new EVM (see GetDefaultEVM)
type defaultEVMProvider struct {
	bc *BlockChain
}

func (p *defaultEVMProvider) EVM(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM {
	// the coinbase of a header of a Tendermint chain is the address of its proposer: it is set in Prepare, whereas the
	// seal of the proposer is not in the header yet when the proposer finalizes the block (Autonity 1.1.1 pays the
	// proposer from the finalization, so the proposer and the verifiers have to use the same one)
	coinbase := header.Coinbase
	evmContext := vm.BlockContext{
		CanTransfer: CanTransfer,
		Transfer:    Transfer,
		GetHash:     GetHashFn(header, p.bc),
		Coinbase:    coinbase,
		BlockNumber: new(big.Int).Set(header.Number),
		Time:        new(big.Int).SetUint64(header.Time),
		GasLimit:    header.GasLimit,
		Difficulty:  header.Difficulty,

		ActivityProof:      header.ActivityProof,
		ActivityProofRound: header.ActivityProofRound,
	}
	txContext := vm.TxContext{
		Origin:   origin,
		GasPrice: new(big.Int).SetUint64(0x0),
	}
	vmConfig := *p.bc.GetVMConfig()
	// The contract calls of the blocks (Finalize, the protocol contracts) belong to no transaction: the tracing
	// hooks of the live tracer, which have a start and an end for a transaction only, are not called for them.
	vmConfig.Tracer = nil
	evm := vm.NewEVM(evmContext, txContext, statedb, statedb, p.bc.Config(), vmConfig)
	return evm
}
