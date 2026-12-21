// Copyright 2015 The go-ethereum Authors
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

package core

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/contracts/autonity"
	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// StateProcessor is a basic Processor, which takes care of transitioning
// state from one point to another.
//
// StateProcessor implements Processor.
type StateProcessor struct {
	config            *params.ChainConfig // Chain configuration options
	bc                *BlockChain         // Canonical block chain
	engine            consensus.Engine    // Consensus engine used for block rewards
	autonityContract  *autonity.Contract
	protocolContracts *autonity_tendermint_0130.ProtocolContracts
}

// NewStateProcessor initialises a new StateProcessor.
func NewStateProcessor(config *params.ChainConfig, bc *BlockChain, engine consensus.Engine) *StateProcessor {
	return &StateProcessor{
		config: config,
		bc:     bc,
		engine: engine,
	}
}

func (p *StateProcessor) SetAutonityContract(contract *autonity.Contract) {
	p.autonityContract = contract
}

func (p *StateProcessor) SetProtocolContracts(contract *autonity_tendermint_0130.ProtocolContracts) {
	p.protocolContracts = contract
}

// Process processes the state changes according to the Ethereum rules by running
// the transaction messages using the statedb and applying any rewards to both
// the processor (coinbase) and any included uncles.
//
// Process returns the receipts and logs accumulated during the process and
// returns the amount of gas that was used in the process. If any of the
// transactions failed to execute due to insufficient gas it will return an error.
func (p *StateProcessor) Process(block *types.Block, statedb, privateState *state.StateDB, cfg vm.Config) (types.Receipts, types.Receipts, []*types.Log, uint64, *types.Epoch, *types.ContractsConfig, error) {

	var (
		receipts = make(types.Receipts, 0, len(block.Transactions()))
		usedGas  = new(uint64)
		header   = block.Header()
		allLogs  []*types.Log
		gp       = new(GasPool).AddGas(block.GasLimit())

		privateReceipts types.Receipts
	)

	// Mutate the block and state according to any hard-fork specs
	if p.config.DAOForkSupport && p.config.DAOForkBlock != nil && p.config.DAOForkBlock.Cmp(block.Number()) == 0 {
		misc.ApplyDAOHardFork(statedb, block.Number())
	}

	var contractMinGasPrice = new(big.Int)
	if (p.bc.Config().Istanbul != nil || p.bc.Config().SportDAO != nil) && p.autonityContract != nil {
		contractMinGasPrice = minGasPrice(p.bc.Config(), p.autonityContract, block.Header(), statedb)
	} else if p.bc.Config().ZBFT != nil {
		// a ZBFT chain has no minimum base fee of a contract: the pool and the config of the chain say what a transaction pays
	} else if p.bc.Config().Tendermint != nil && p.protocolContracts != nil {
		// the minimum base fee of the contracts config of the previous block (Autonity 1.1.1)
		if eip1559, err := p.bc.Eip1559ParamsByHeight(block.NumberU64()); err == nil && eip1559.MinBaseFee != nil {
			contractMinGasPrice.Set(eip1559.MinBaseFee)
		}
	} else {
		msg := "Wont set Istanbul Tendermint SportDAO GetMinimumGasPrice, is this correct ? "
		if p.config.PoW == nil { // a chain of proof of work has no such contract: no line for each block
			log.Warn(msg)
		}
		//panic(msg)
	}
	// EIP-4788: the beacon block root of the parent goes to the beacon roots contract, before any transaction.
	if beaconRoot := block.BeaconRoot(); beaconRoot != nil {
		// A live tracer sees the call between OnSystemCallStart and OnSystemCallEnd (go-ethereum 1.14.2).
		context := NewEVMBlockContext(header, p.bc, nil)
		vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, p.config, cfg)
		ProcessBeaconBlockRoot(*beaconRoot, vmenv, statedb)
	}
	// EIP-2935: the hash of the parent goes to the history storage contract, before any transaction (Prague).
	if p.config.IsPrague(block.Number(), block.Time()) {
		context := NewEVMBlockContext(header, p.bc, nil)
		vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, p.config, cfg)
		ProcessParentBlockHash(block.ParentHash(), vmenv, statedb)
	}
	// A stage B chain verifies the proofs of the anonymous operations of the block first, in parallel (the execution then finds them in the
	// cache of the verifier): see vm.PreverifyStageB.
	if p.config.ZBFT != nil && p.config.ZBFT.StageB != nil {
		signer := types.MakeSigner(p.config, header.Number, header.Time)
		var froms []common.Address
		var datas [][]byte
		for _, tx := range block.Transactions() {
			var data []byte
			from := common.Address{}
			if to := tx.To(); to != nil && *to == params.ZBFTStakingAddress && !tx.IsPrivateOn(p.config.ChainID) {
				if f, err := types.Sender(signer, tx); err == nil {
					data, from = tx.Data(), f
				}
			}
			froms, datas = append(froms, from), append(datas, data)
		}
		vm.PreverifyStageB(statedb, p.config, header.Number.Uint64(), froms, datas)
	}
	// Iterate over and process the individual transactions
	for i, tx := range block.Transactions() {
		statedb.SetTxContext(tx.Hash(), i)

		if (p.bc.Config().Istanbul != nil || p.bc.Config().SportDAO != nil) && p.autonityContract != nil {
			if contractMinGasPrice.Uint64() != 0 {
				if tx.GasPrice().Cmp(contractMinGasPrice) == -1 {
					return nil, nil, nil, 0, nil, nil, errors.New("autonityContract, gas price must be greater minGasPrice")
				}
			}
		} else if p.bc.Config().ZBFT != nil {
			// see above
		} else if p.bc.Config().Tendermint != nil && p.protocolContracts != nil {
			if contractMinGasPrice.Uint64() != 0 {
				if tx.GasPrice().Cmp(contractMinGasPrice) == -1 {
					return nil, nil, nil, 0, nil, nil, errors.New("protocolContracts, gas price must be greater minGasPrice")
				}
			}
		} else {
			msg := "Wont set Istanbul Tendermint SportDAO Process, is this correct ? "
			if p.config.PoW == nil { // and none for each transaction
				log.Warn(msg)
			}
			//panic(msg)
		}

		privateState.SetTxContext(tx.Hash(), i)

		receipt, privateReceipt, err := ApplyTransaction(p.config, p.bc, nil, gp, statedb, privateState, header, tx, usedGas, cfg)
		if err != nil {
			return nil, nil, nil, 0, nil, nil, fmt.Errorf("could not apply tx %d [%v]: %w", i, tx.Hash().Hex(), err)
		}
		receipts = append(receipts, receipt)
		allLogs = append(allLogs, receipt.Logs...)

		// if the private receipt is nil this means the tx was public
		// and we do not need to apply the additional logic.
		if privateReceipt != nil {
			privateReceipts = append(privateReceipts, privateReceipt)
			allLogs = append(allLogs, privateReceipt.Logs...)
		}
	}
	// The requests of Prague (EIP-7685): the deposit logs and the queues of the withdrawal (EIP-7002) and
	// consolidation (EIP-7251) contracts. They are committed to by the header: it has the hash of them.
	if p.config.IsPrague(block.Number(), block.Time()) {
		context := NewEVMBlockContext(header, p.bc, nil)
		vmenv := vm.NewEVM(context, vm.TxContext{}, statedb, statedb, p.config, cfg)
		requests, err := ProcessRequests(p.config, vmenv, statedb, publicLogs(receipts))
		if err != nil {
			return nil, nil, nil, 0, nil, nil, err
		}
		if header.RequestsHash == nil {
			return nil, nil, nil, 0, nil, nil, errors.New("block of the Prague fork has no requests hash")
		}
		if have, want := types.CalcRequestsHash(requests), *header.RequestsHash; have != want {
			return nil, nil, nil, 0, nil, nil, fmt.Errorf("invalid requests hash (remote: %x local: %x)", want, have)
		}
	} else if header.RequestsHash != nil {
		return nil, nil, nil, 0, nil, nil, errors.New("block has a requests hash before the Prague fork")
	}
	if (p.bc.chainConfig.Istanbul != nil || p.bc.chainConfig.SportDAO != nil) && p.autonityContract != nil {
		err := redistributeFees(p.bc.Config(), p.autonityContract, block.Header(), block.Transactions(), receipts, statedb)
		if err != nil {
			log.Error("Could not ApplyPerformRedistribution on smart contract, ", "err", err)
			return nil, nil, nil, 0, nil, nil, err
		}
	} else if p.bc.chainConfig.ZBFT != nil || (p.bc.chainConfig.Tendermint != nil && p.protocolContracts != nil) {
		// the Tendermint and ZBFT chains finalize below
	} else {
		msg := "Wont set Istanbul Tendermint SportDAO ApplyPerformRedistribution, is this correct ? "
		if p.config.PoW == nil {
			log.Warn(msg)
		}
		//panic(msg)
	}
	// Finalize the block, applying any consensus engine specific extras (e.g. block rewards)
	if epochEngine, ok := p.engine.(consensus.EpochEngine); ok && p.bc.chainConfig.IsEpochChain() {
		// The finalization of the protocol contracts of a Tendermint chain has a receipt, the last of the block,
		// and gives the epoch the block ends (nil if none) and the contracts config (Autonity 1.1.1).
		receipt, epoch, contractsConfig, err := epochEngine.FinalizeEpoch(p.bc, header, statedb, block.Transactions(), block.Uncles(), receipts)
		if err != nil {
			log.Error("could not finalize block", "err", err)
			return nil, nil, nil, 0, nil, nil, err
		}
		// a ZBFT chain has no contract to finalize and so no receipt for it
		if receipt != nil {
			receipts = append(receipts, receipt)
			allLogs = append(allLogs, receipt.Logs...)
		}
		return receipts, privateReceipts, allLogs, *usedGas, epoch, contractsConfig, nil
	}
	p.engine.Finalize(p.bc, header, statedb, block.Transactions(), block.Uncles(), receipts, block.Withdrawals())

	return receipts, privateReceipts, allLogs, *usedGas, nil, nil, nil
}

// ApplyTransaction attempts to apply a transaction to the given state database
// and uses the input parameters for its environment. It returns the receipt
// for the transaction, gas used and an error if the transaction failed,
// indicating the block was invalid.
func ApplyTransaction(config *params.ChainConfig, bc *BlockChain, author *common.Address, gp *GasPool, statedb, privateState *state.StateDB, header *types.Header, tx *types.Transaction, usedGas *uint64, cfg vm.Config) (receipt *types.Receipt, privateReceipt *types.Receipt, err error) {
	return ApplyTransactionChecked(config, bc, author, gp, statedb, privateState, header, tx, usedGas, cfg, nil)
}

// LogsCheck is told what a transaction has used and logged before it is finalised: privateLogs is nil for a public one.
type LogsCheck func(usedGas uint64, logs, privateLogs []*types.Log) error

// ApplyTransactionChecked is ApplyTransaction which a caller can still refuse by what the transaction logged. When check
// returns an error, so does this, and the snapshots which the caller took of the two states before are still good: nothing
// is finalised, usedGas is as it was, and only the gas pool has to be set back, as for any transaction which fails here.
func ApplyTransactionChecked(config *params.ChainConfig, bc *BlockChain, author *common.Address, gp *GasPool, statedb, privateState *state.StateDB, header *types.Header, tx *types.Transaction, usedGas *uint64, cfg vm.Config, check LogsCheck) (receipt *types.Receipt, privateReceipt *types.Receipt, err error) {
	//if Smilo is enabled and transaction is Private, set the PrivateStateDB = StateDB
	if !config.IsSmilo || !tx.IsPrivate() {
		privateState = statedb
	}

	if !config.IsGas && tx.GasPrice() != nil && tx.GasPrice().Cmp(common.Big0) > 0 {
		return nil, nil, ErrInvalidGasPrice
	}
	// Only the parties of a private transaction run it, so what it uses must not
	// reach the public state: with a gas price, nodes would end up with different
	// balances. The pool refuses one, a block must not carry one either.
	if config.IsSmilo && tx.IsPrivate() && tx.GasPrice() != nil && tx.GasPrice().Sign() != 0 {
		return nil, nil, ErrInvalidGasPrice
	}
	// The same holds for value. The pool refuses it, a block must not carry it either.
	if config.IsSmilo && tx.IsPrivate() && tx.Value().Sign() != 0 {
		return nil, nil, ErrPrivateValue
	}

	msg, err := TransactionToMessage(tx, types.MakeSigner(config, header.Number, header.Time), header.BaseFee)
	if err != nil {
		return nil, nil, err
	}
	blockNumber, blockHash := header.Number, header.Hash()
	// Create a new context to be used in the EVM environment
	var chain ChainContext = bc
	if bc == nil {
		// The generator of chains has no chain: it gives the configuration, and no header for BLOCKHASH.
		chain = &noChain{config: config}
	}
	blockContext := NewEVMBlockContext(header, chain, author)
	txContext := NewEVMTxContext(msg)
	// Create a new environment which holds all relevant information
	// about the transaction and calling mechanisms. The access list of Berlin is
	// prepared by the state transition.
	vmenv := vm.NewEVM(blockContext, txContext, statedb, privateState, config, cfg)
	if bc != nil && bc.jumpDestCache != nil {
		// The JUMPDEST analysis of a code is shared by the transactions and the blocks (go-ethereum 1.17.4).
		vmenv.SetJumpDestCache(bc.jumpDestCache)
	}

	// The tracer is told about the start and the end of the transaction, private ones included: the
	// execution of the node which runs a private transaction is traced as any other. The receipt which
	// is passed to OnTxEnd is the public one.
	if vmenv.Config.Tracer != nil && vmenv.Config.Tracer.OnTxStart != nil {
		vmenv.Config.Tracer.OnTxStart(vmenv.GetVMContext(), tx, msg.From)
		if vmenv.Config.Tracer.OnTxEnd != nil {
			defer func() {
				vmenv.Config.Tracer.OnTxEnd(receipt, err)
			}()
		}
	}

	// Apply the transaction to the current state (included in the env)
	result, err := ApplyMessage(vmenv, msg, gp)
	if err != nil {
		return nil, nil, err
	}
	if check != nil {
		var privateLogs []*types.Log
		if privateState != statedb {
			privateLogs = privateState.GetLogs(tx.Hash(), blockNumber.Uint64(), blockHash, header.Time)
		}
		if err := check(result.UsedGas, statedb.GetLogs(tx.Hash(), blockNumber.Uint64(), blockHash, header.Time), privateLogs); err != nil {
			return nil, nil, err
		}
	}

	// Update the state with pending changes.
	var root []byte
	if config.IsByzantium(blockNumber) {
		statedb.Finalise(true)
	} else {
		root = statedb.IntermediateRoot(config.IsEIP158(blockNumber)).Bytes()
	}
	*usedGas += result.UsedGas

	// If this is a private transaction, the public receipt should always
	// indicate success.
	publicFailed := !(config.IsSmilo && tx.IsPrivate()) && result.Failed()

	// Create a new receipt for the transaction, storing the intermediate root and gas used
	// by the tx.
	receipt = makeReceipt(vmenv, result, publicFailed, statedb, blockNumber, blockHash, header.Time, tx, *usedGas, root)

	// If Smilo is enabled and transaction is Vault, generate Vault Receipt data
	if config.IsSmilo && tx.IsPrivate() {
		var privateRoot []byte
		if config.IsByzantium(header.Number) {
			privateState.Finalise(true)
		} else {
			privateRoot = privateState.IntermediateRoot(config.IsEIP158(header.Number)).Bytes()
		}
		privateReceipt = types.NewReceipt(privateRoot, result.Failed(), *usedGas)
		privateReceipt.TxHash = tx.Hash()
		privateReceipt.GasUsed = result.UsedGas
		if msg.To == nil {
			privateReceipt.ContractAddress = crypto.CreateAddress(vmenv.TxContext.Origin, tx.Nonce())
		}

		privateReceipt.Logs = privateState.GetLogs(tx.Hash(), blockNumber.Uint64(), blockHash, header.Time)
		privateReceipt.Bloom = types.CreateBloom(privateReceipt)
	}

	return receipt, privateReceipt, err
}

// noChain is the chain context of a transaction which runs without a chain (the generator of chains).
type noChain struct{ config *params.ChainConfig }

func (c *noChain) Engine() consensus.Engine                    { return nil }
func (c *noChain) Config() *params.ChainConfig                 { return c.config }
func (c *noChain) GetHeader(common.Hash, uint64) *types.Header { return nil }

// MakeReceipt generates the receipt object for a transaction given its execution result. It is the receipt of a
// public transaction: the status is the result of the execution.
func MakeReceipt(evm *vm.EVM, result *ExecutionResult, statedb *state.StateDB, blockNumber *big.Int, blockHash common.Hash, blockTime uint64, tx *types.Transaction, usedGas uint64, root []byte) *types.Receipt {
	return makeReceipt(evm, result, result.Failed(), statedb, blockNumber, blockHash, blockTime, tx, usedGas, root)
}

// makeReceipt generates the public receipt of a transaction. The status is failed if failed is set: a private
// transaction is always successful in the public state.
func makeReceipt(evm *vm.EVM, result *ExecutionResult, failed bool, statedb *state.StateDB, blockNumber *big.Int, blockHash common.Hash, blockTime uint64, tx *types.Transaction, usedGas uint64, root []byte) *types.Receipt {
	receipt := &types.Receipt{Type: tx.Type(), PostState: root, CumulativeGasUsed: usedGas}
	if failed {
		receipt.Status = types.ReceiptStatusFailed
	} else {
		receipt.Status = types.ReceiptStatusSuccessful
	}
	receipt.TxHash = tx.Hash()
	receipt.GasUsed = result.UsedGas
	if evm.TxContext.GasPrice != nil {
		receipt.EffectiveGasPrice = new(big.Int).Set(evm.TxContext.GasPrice)
	}

	if tx.Type() == types.BlobTxType {
		receipt.BlobGasUsed = uint64(len(tx.BlobHashes()) * params.BlobTxBlobGasPerBlob)
		receipt.BlobGasPrice = evm.Context.BlobBaseFee
	}

	// If the transaction created a contract, store the creation address in the receipt.
	if tx.To() == nil {
		receipt.ContractAddress = crypto.CreateAddress(evm.TxContext.Origin, tx.Nonce())
	}

	// Set the receipt logs and create the bloom filter.
	receipt.Logs = statedb.GetLogs(tx.Hash(), blockNumber.Uint64(), blockHash, blockTime)
	receipt.Bloom = types.CreateBloom(receipt)
	receipt.BlockHash = blockHash
	receipt.BlockNumber = blockNumber
	receipt.TransactionIndex = uint(statedb.TxIndex())
	return receipt
}

// onSystemCallStart tells a live tracer about a system call (the hook with the context of the VM when it has one).
func onSystemCallStart(tracer *tracing.Hooks, ctx *tracing.VMContext) {
	if tracer.OnSystemCallStartV2 != nil {
		tracer.OnSystemCallStartV2(ctx)
	} else if tracer.OnSystemCallStart != nil {
		tracer.OnSystemCallStart()
	}
}

// systemCall runs a call of the system address (EIP-4788, EIP-2935, EIP-7002, EIP-7251) on the public state:
// the contracts of the system live there and nowhere else. It is seen by a live tracer between OnSystemCallStart
// and OnSystemCallEnd. A failing call is ignored here (the beacon root call); the request calls of the
// Prague fork fail the block (processRequestsSystemCall). A system contract which is not deployed does nothing.
func systemCall(vmenv *vm.EVM, statedb *state.StateDB, to common.Address, data []byte) (ret []byte, err error) {
	if tracer := vmenv.Config.Tracer; tracer != nil {
		onSystemCallStart(tracer, vmenv.GetVMContext())
		if tracer.OnSystemCallEnd != nil {
			defer tracer.OnSystemCallEnd()
		}
	}
	msg := &Message{
		From:      params.SystemAddress,
		GasLimit:  30_000_000,
		GasPrice:  common.Big0,
		GasFeeCap: common.Big0,
		GasTipCap: common.Big0,
		To:        &to,
		Data:      data,
	}
	vmenv.Reset(NewEVMTxContext(msg), statedb)
	statedb.AddAddressToAccessList(to)
	ret, _, err = vmenv.Call(msg.From, *msg.To, msg.Data, 30_000_000, common.U2560, false)
	statedb.Finalise(true)
	return ret, err
}

// ProcessBeaconBlockRoot applies the EIP-4788 system call to the beacon block root
// contract. This method is exported to be used in tests.
func ProcessBeaconBlockRoot(beaconRoot common.Hash, vmenv *vm.EVM, statedb *state.StateDB) {
	// If EIP-4788 is enabled, we need to invoke the beaconroot storage contract with
	// the new root
	_, _ = systemCall(vmenv, statedb, params.BeaconRootsAddress, beaconRoot[:])
}

// ProcessParentBlockHash stores the parent block hash in the history storage contract
// as per EIP-2935. Like the beacon root call it is an unchecked system call: a
// failure is ignored (as the specification says) instead of stopping the node.
func ProcessParentBlockHash(prevHash common.Hash, vmenv *vm.EVM, statedb *state.StateDB) {
	_, _ = systemCall(vmenv, statedb, params.HistoryStorageAddress, prevHash.Bytes())
}

// ProcessWithdrawalQueue calls the EIP-7002 withdrawal queue contract.
// It appends the opaque request data returned by the contract.
func ProcessWithdrawalQueue(requests *[][]byte, vmenv *vm.EVM, statedb *state.StateDB) error {
	return processRequestsSystemCall(requests, vmenv, statedb, 0x01, params.WithdrawalQueueAddress)
}

// ProcessConsolidationQueue calls the EIP-7251 consolidation queue contract.
// It appends the opaque request data returned by the contract.
func ProcessConsolidationQueue(requests *[][]byte, vmenv *vm.EVM, statedb *state.StateDB) error {
	return processRequestsSystemCall(requests, vmenv, statedb, 0x02, params.ConsolidationQueueAddress)
}

func processRequestsSystemCall(requests *[][]byte, vmenv *vm.EVM, statedb *state.StateDB, requestType byte, addr common.Address) error {
	ret, err := systemCall(vmenv, statedb, addr, nil)
	if err != nil {
		return fmt.Errorf("system call failed to execute: %v", err)
	}
	if len(ret) == 0 {
		return nil // skip empty output
	}

	// Append prefixed requestsData to the requests list.
	requestsData := make([]byte, len(ret)+1)
	requestsData[0] = requestType
	copy(requestsData[1:], ret)
	*requests = append(*requests, requestsData)
	return nil
}

var depositTopic = common.HexToHash("0x649bbc62d0e31342afea4e5cd82d4049e7e1ee912fc0889aa790803be39038c5")

// ParseDepositLogs extracts the EIP-6110 deposit values from logs emitted by
// BeaconDepositContract.
func ParseDepositLogs(requests *[][]byte, logs []*types.Log, config *params.ChainConfig) error {
	deposits := make([]byte, 1) // note: first byte is 0x00 (== deposit request type)
	for _, log := range logs {
		if log.Address == config.DepositContractAddress && len(log.Topics) > 0 && log.Topics[0] == depositTopic {
			request, err := types.DepositLogToRequest(log.Data)
			if err != nil {
				return fmt.Errorf("unable to parse deposit data: %v", err)
			}
			deposits = append(deposits, request...)
		}
	}
	if len(deposits) > 1 {
		*requests = append(*requests, deposits)
	}
	return nil
}

// ProcessRequests collects the requests of a block of the Prague fork (EIP-7685) at its end: the deposits of
// the logs (EIP-6110, only if the chain has a deposit contract), then what the queue contracts of the withdrawal
// (EIP-7002) and of the consolidation (EIP-7251) hand out. The system calls change the public state. The result is
// not nil, also when there are no requests: its hash is types.EmptyRequestsHash then.
func ProcessRequests(config *params.ChainConfig, vmenv *vm.EVM, statedb *state.StateDB, logs []*types.Log) ([][]byte, error) {
	requests := [][]byte{}
	if config.DepositContractAddress != (common.Address{}) {
		if err := ParseDepositLogs(&requests, logs, config); err != nil {
			return nil, fmt.Errorf("failed to parse deposit logs: %w", err)
		}
	}
	if err := ProcessWithdrawalQueue(&requests, vmenv, statedb); err != nil {
		return nil, fmt.Errorf("failed to process withdrawal queue: %w", err)
	}
	if err := ProcessConsolidationQueue(&requests, vmenv, statedb); err != nil {
		return nil, fmt.Errorf("failed to process consolidation queue: %w", err)
	}
	return requests, nil
}

// publicLogs is the logs of the public receipts: the deposit contract is a public contract.
func publicLogs(receipts types.Receipts) []*types.Log {
	var logs []*types.Log
	for _, receipt := range receipts {
		logs = append(logs, receipt.Logs...)
	}
	return logs
}
