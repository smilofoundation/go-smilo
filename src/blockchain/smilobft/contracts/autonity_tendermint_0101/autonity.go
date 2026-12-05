package autonity_tendermint_0101

import (
	"errors"
	"math/big"
	"sort"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

var ErrAutonityContract = errors.New("could not call Autonity contract")
var ErrWrongParameter = errors.New("wrong parameter")
var Deployer = common.Address{}
var ContractAddress = crypto.CreateAddress(Deployer, 0)

const ABISPEC = "ABISPEC"

// EVMProvider provides a new evm. This allows us to decouple the contract from *params.ChainConfig which is required to build a new evm.
type EVMProvider interface {
	EVM(header *types.Header, origin common.Address, statedb *state.StateDB) *vm.EVM
}

type Blockchainer interface {
	// UpdateEnodeWhitelist and ReadEnodeWhitelist are go-smilo's network permissioning (--permissioned):
	// Autonity 0.10.1 removed it, go-smilo takes the enodes of the committee as the whitelist.
	UpdateEnodeWhitelist(newWhitelist *types.Nodes)
	ReadEnodeWhitelist(EnableNodePermissionFlag bool) *types.Nodes

	PutKeyValue(key []byte, value []byte) error
}

type Contract struct {
	evmProvider       EVMProvider
	operator          common.Address
	initialMinBaseFee uint64
	contractABI       *abi.ABI
	stringABI         string
	bc                Blockchainer

	sync.RWMutex
}

func NewAutonityContract(
	bc Blockchainer,
	operator common.Address,
	minBaseFee uint64,
	ABI string,
	evmProvider EVMProvider,
) (*Contract, error) {
	contract := Contract{
		stringABI:         ABI,
		operator:          operator,
		initialMinBaseFee: minBaseFee,
		bc:                bc,
		evmProvider:       evmProvider,
	}
	err := contract.upgradeAbiCache(ABI)
	return &contract, err
}

func (ac *Contract) GetCommittee(header *types.Header, statedb *state.StateDB) (types.Committee, error) {
	// The Autonity Contract is not deployed yet at block #1, we return an error if this
	// function is called at this height. In a past version we were returning the genesis committee field
	// but this was at the cost of having a parameter causing circular imports.
	if header.Number.Uint64() <= 1 {
		return nil, errors.New("calling GetCommittee for block #1 or #0")
	}

	var committeeSet types.Committee
	err := ac.AutonityContractCall(statedb, header, "getCommittee", &committeeSet)
	if err != nil {
		return nil, err
	}
	sort.Sort(committeeSet)
	return committeeSet, err
}

func (ac *Contract) GetCommitteeEnodes(block *types.Block, db *state.StateDB) (*types.Nodes, error) {
	return ac.callGetCommitteeEnodes(db, block.Header())
}

// UpdateEnodesWhitelist gives the enodes of the validators (the whole set, not only the committee: a
// validator outside of the committee has to stay connected to follow the chain) to the network permissioning (--permissioned)
// of the node. Block 1 uses the whitelist of the genesis: the contract is deployed in it.
func (ac *Contract) UpdateEnodesWhitelist(state *state.StateDB, block *types.Block) error {
	newWhitelist, err := ac.GetWhitelist(block, state)
	if err != nil {
		log.Error("Could not call contract", "err", err)
		return ErrAutonityContract
	}

	ac.bc.UpdateEnodeWhitelist(newWhitelist)
	return nil
}

// GetWhitelist returns the enodes which a node with network permissioning accepts after the block.
func (ac *Contract) GetWhitelist(block *types.Block, db *state.StateDB) (*types.Nodes, error) {
	if block.Number().Uint64() == 1 {
		// use genesis block whitelist
		return ac.bc.ReadEnodeWhitelist(false), nil
	}
	return ac.callGetValidatorEnodes(db, block.Header())
}

func (ac *Contract) GetMinimumBaseFee(block *types.Header, db *state.StateDB) (uint64, error) {
	if block.Number.Uint64() <= 1 {
		return ac.initialMinBaseFee, nil
	}

	return ac.callGetMinimumBaseFee(db, block)
}

func (ac *Contract) GetProposerFromAC(header *types.Header, db *state.StateDB, height uint64, round int64) common.Address {
	return ac.callGetProposer(db, header, height, round)
}

func (ac *Contract) SetMinimumBaseFee(block *types.Block, db *state.StateDB, price *big.Int) error {
	if block.Number().Uint64() <= 1 {
		return nil
	}

	return ac.callSetMinimumBaseFee(db, block.Header(), price)
}

func (ac *Contract) FinalizeAndGetCommittee(transactions types.Transactions, receipts types.Receipts, header *types.Header, statedb *state.StateDB) (types.Committee, *types.Receipt, error) {
	if header.Number.Uint64() == 0 {
		return nil, nil, nil
	}
	// What the transactions paid for their gas, which state transition credited to the contract:
	// the base fee of the block where there is one (London), and the gas price on a go-smilo chain,
	// which has no base fee.
	blockGas := new(big.Int)
	for i := range transactions {
		price := transactions[i].GasPrice()
		if header.BaseFee != nil {
			price = header.BaseFee
		}
		blockGas.Add(blockGas, new(big.Int).Mul(price, new(big.Int).SetUint64(receipts[i].GasUsed)))
	}

	log.Debug("Finalizing block",
		"balance", statedb.GetBalance(ContractAddress),
		"block", header.Number.Uint64(),
		"gas", blockGas.Uint64())

	upgradeContract, committee, err := ac.callFinalize(statedb, header, blockGas)
	if err != nil {
		return nil, nil, err
	}

	// Create a new receipt for the finalize call
	receipt := types.NewReceipt(nil, false, 0)
	receipt.TxHash = cmn.ACHash(header.Number)
	receipt.GasUsed = 0
	receipt.Logs = statedb.GetLogs(receipt.TxHash, header.Hash())
	receipt.Bloom = types.CreateBloom(types.Receipts{receipt})
	receipt.BlockHash = header.Hash()
	receipt.BlockNumber = header.Number
	receipt.TransactionIndex = uint(statedb.TxIndex())

	log.Debug("Finalizing block", "contract upgrade", upgradeContract)

	if upgradeContract {
		// warning prints for failure rather than returning error to stuck engine.
		// in any failure, the state will be rollback to snapshot.
		err = ac.performContractUpgrade(statedb, header)
		if err != nil {
			log.Warn("Autonity Contract Upgrade Failed", "err", err)
		}
	}
	return committee, receipt, nil
}

func (ac *Contract) performContractUpgrade(statedb *state.StateDB, header *types.Header) error {
	log.Warn("Initiating Autonity Contract upgrade", "header", header.Number.Uint64())

	// get contract binary and abi set by system operator before.
	bytecode, newAbi, errContract := ac.callRetrieveContract(statedb, header)
	if errContract != nil {
		return errContract
	}

	// take snapshot in case of roll back to former view.
	snapshot := statedb.Snapshot()

	if err := ac.updateAutonityContract(header, statedb, bytecode); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// The constructor of the new contract does not select a committee, which is
	// needed already to pick the proposer of the next block. A contract unable to
	// compute one would halt the chain, so the upgrade is rolled back instead.
	if err := ac.callComputeCommittee(statedb, header, newAbi); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// save new abi in persistent, once node reset, it load from persistent level db.
	if err := ac.bc.PutKeyValue([]byte(ABISPEC), []byte(newAbi)); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// upgrade ac.ContractStateStore too right after the contract upgrade successfully.
	if err := ac.upgradeAbiCache(newAbi); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}
	log.Info("Autonity Contract upgrade success")
	return nil
}

//func (ac *Contract) Address() common.Address {
//	if reflect.DeepEqual(ac.address, common.Address{}) {
//		addr, err := ac.bc.Config().AutonityContractConfig.GetContractAddress()
//		if err != nil {
//			log.Error("Cant get contract address", "err", err)
//		}
//		return addr
//	}
//	return ac.address
//}

func (ac *Contract) upgradeAbiCache(newAbi string) error {
	ac.Lock()
	defer ac.Unlock()
	newABI, err := abi.JSON(strings.NewReader(newAbi))
	if err != nil {
		return err
	}

	ac.contractABI = &newABI
	ac.stringABI = newAbi
	return nil
}

// StringABI returns the current autonity contract ABI in string format
func (ac *Contract) StringABI() string {
	return ac.stringABI
}

// ABI returns the current autonity contract's ABI
func (ac *Contract) ABI() *abi.ABI {
	return ac.contractABI
}
