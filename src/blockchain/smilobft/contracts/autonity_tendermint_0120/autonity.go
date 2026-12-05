package autonity_tendermint_0120

import (
	"bytes"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/params/generated"
	"math/big"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

var (
	DeployerAddress               = common.Address{}
	AutonityContractAddress       = crypto.CreateAddress(DeployerAddress, 0)
	AccountabilityContractAddress = crypto.CreateAddress(DeployerAddress, 1)
	OracleContractAddress         = crypto.CreateAddress(DeployerAddress, 2)
	ACUContractAddress            = crypto.CreateAddress(DeployerAddress, 3)
	SupplyControlContractAddress  = crypto.CreateAddress(DeployerAddress, 4)
	StabilizationContractAddress  = crypto.CreateAddress(DeployerAddress, 5)
	AutonityABIKey                = []byte("ABISPEC")
)

// Errors
var (
	ErrAutonityContract = errors.New("could not call Autonity contract")
	ErrWrongParameter   = errors.New("wrong parameter")
	ErrNoAutonityConfig = errors.New("autonity section missing from genesis")
)

// EVMProvider provides a new evm. This allows us to decouple the contract from *core.blockchain which is required to build a new evm.
type EVMProvider func(header *types.Header, origin common.Address, statedb *state.StateDB) *vm.EVM

// GenesisEVMProvider returns new, preconfigured EVM. Useful for genesis EVMs which depends on fixed set of parameters
// which can be closed in this function
type GenesisEVMProvider func(statedb *state.StateDB) *vm.EVM

type EVMContract struct {
	evmProvider EVMProvider
	contractABI *abi.ABI
	db          ethdb.Database
	chainConfig *params.ChainConfig

	sync.RWMutex
}

func NewEVMContract(evmProvider EVMProvider, contractABI *abi.ABI, db ethdb.Database, chainConfig *params.ChainConfig) *EVMContract {
	return &EVMContract{
		evmProvider: evmProvider,
		contractABI: contractABI,
		db:          db,
		chainConfig: chainConfig,
	}
}

//revive:disable:exported - Autonity is one of the contracts, so repetitive naming here is justified
type AutonityContract struct {
	EVMContract

	proposers map[uint64]map[int64]common.Address
}

type ProtocolContracts struct {
	AutonityContract
	*Accountability
}

func NewProtocolContracts(config *params.ChainConfig, db ethdb.Database, provider EVMProvider, contractBackend bind.ContractBackend) (*ProtocolContracts, error) {
	if config.AutonityContractConfig == nil {
		return nil, ErrNoAutonityConfig
	}
	ABI, err := autonityABI(config.AutonityContractConfig)
	if err != nil {
		return nil, err
	}
	// Retrieve a potentially updated ABI from the database
	if raw, err := rawdb.GetKeyValue(db, AutonityABIKey); err == nil || raw != nil {
		jsonABI, err := abi.JSON(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		ABI = &jsonABI
	}
	// without a backend (a chain which is not run by a node, such as the ones of tests) the node
	// can not read the events of the accountability contract
	var accountabilityContract *Accountability
	if contractBackend != nil {
		accountabilityContract, _ = NewAccountability(AccountabilityContractAddress, contractBackend)
	}

	contract := ProtocolContracts{
		AutonityContract: AutonityContract{
			EVMContract: EVMContract{
				evmProvider: provider,
				contractABI: ABI,
				db:          db,
				chainConfig: config,
			},
			proposers: make(map[uint64]map[int64]common.Address),
		},
		Accountability: accountabilityContract,
	}
	return &contract, nil
}

// autonityABI is the ABI of the Autonity contract of the genesis: the ABI of the genesis (a chain with its own
// contract), or the one of this release. go-smilo keeps the ABI as JSON text in the genesis.
func autonityABI(genesis *params.AutonityContractGenesis) (*abi.ABI, error) {
	if genesis.ABI == "" {
		return &generated.AutonityAbi, nil
	}
	parsed, err := abi.JSON(strings.NewReader(genesis.ABI))
	if err != nil {
		return nil, fmt.Errorf("invalid abi of the autonity contract: %w", err)
	}
	return &parsed, nil
}

func (c *AutonityContract) CommitteeEnodes(block *types.Block, db *state.StateDB) (*types.Nodes, error) {
	return c.callGetCommitteeEnodes(db, block.Header())
}

// ValidatorEnodes gives the enodes of the validators (the whole set, not only the committee: a validator
// outside of the committee has to stay connected to follow the chain). go-smilo's network permissioning
// (--permissioned) takes them as its whitelist; Autonity 0.10.1 removed the permissioning, go-smilo keeps it.
func (c *AutonityContract) ValidatorEnodes(db *state.StateDB, header *types.Header) (*types.Nodes, error) {
	return c.callGetValidatorEnodes(db, header)
}

func (c *AutonityContract) MinimumBaseFee(block *types.Header, db *state.StateDB) (uint64, error) {
	if block.Number.Uint64() <= 1 {
		return c.chainConfig.AutonityContractConfig.MinBaseFee, nil
	}
	return c.callGetMinimumBaseFee(db, block)
}

func (c *AutonityContract) Proposer(header *types.Header, _ *state.StateDB, height uint64, round int64) common.Address {
	c.Lock()
	defer c.Unlock()
	roundMap, ok := c.proposers[height]
	if !ok {
		p := c.electProposer(header, height, round)
		roundMap = make(map[int64]common.Address)
		roundMap[round] = p
		c.proposers[height] = roundMap
		// since the growing of blockchain height, so most of the case we can use the latest buffered height to gc the buffer.
		c.trimProposerCache(height)
		return p
	}

	proposer, ok := roundMap[round]
	if !ok {
		p := c.electProposer(header, height, round)
		c.proposers[height][round] = p
		return p
	}

	return proposer
}

// electProposer is a part of consensus, that it elect proposer from parent header's committee list which was returned
// from autonity contract stable ordered by voting power in evm context.
func (c *AutonityContract) electProposer(parentHeader *types.Header, height uint64, round int64) common.Address {
	seed := big.NewInt(constants.MaxRound)
	totalVotingPower := big.NewInt(0)
	for _, c := range parentHeader.Committee {
		totalVotingPower.Add(totalVotingPower, c.VotingPower)
	}

	// for power weighted sampling, we distribute seed into a 256bits key-space, and compute the hit index.
	h := new(big.Int).SetUint64(height)
	r := new(big.Int).SetInt64(round)
	key := r.Add(r, h.Mul(h, seed))
	value := new(big.Int).SetBytes(crypto.Keccak256(key.Bytes()))
	index := value.Mod(value, totalVotingPower)

	// find the index hit which committee member which line up in the committee list.
	// we assume there is no 0 stake/power validators.
	counter := new(big.Int).SetUint64(0)
	for _, c := range parentHeader.Committee {
		counter.Add(counter, c.VotingPower)
		if index.Cmp(counter) == -1 {
			return c.Address
		}
	}

	// otherwise, we elect with round-robin.
	return parentHeader.Committee[round%int64(len(parentHeader.Committee))].Address
}

func (c *AutonityContract) trimProposerCache(height uint64) {
	if len(c.proposers) > consensus.AccountabilityHeightRange*2 && height > consensus.AccountabilityHeightRange*2 {
		gcFrom := height - consensus.AccountabilityHeightRange*2
		// keep at least consensus.AccountabilityHeightRange heights in the buffer.
		for i := uint64(0); i < consensus.AccountabilityHeightRange; i++ {
			gcHeight := gcFrom + i
			delete(c.proposers, gcHeight)
		}
	}
}

func (c *AutonityContract) FinalizeAndGetCommittee(header *types.Header, statedb *state.StateDB) (types.Committee, *types.Receipt, error) {
	if header.Number.Uint64() == 0 {
		return nil, nil, nil
	}

	log.Debug("Finalizing block",
		"balance", statedb.GetBalance(AutonityContractAddress),
		"block", header.Number.Uint64())

	upgradeContract, committee, err := c.callFinalize(statedb, header)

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

	if upgradeContract {
		// warning prints for failure rather than returning error to stuck engine.
		// in any failure, the state will be rollback to snapshot.
		if err = c.upgradeAutonityContract(statedb, header); err != nil {
			log.Warn("Autonity Contracts Upgrade Failed", "err", err)
		}
	}
	return committee, receipt, nil
}

func (c *AutonityContract) upgradeAutonityContract(statedb *state.StateDB, header *types.Header) error {
	log.Info("Initiating Autonity Contracts upgrade", "header", header.Number.Uint64())

	// get contract binary and abi set by system operator before.
	bytecode, newAbi, errContract := c.callRetrieveContract(statedb, header)
	if errContract != nil {
		return errContract
	}

	// take snapshot in case of roll back to former view.
	snapshot := statedb.Snapshot()
	if err := c.replaceAutonityBytecode(header, statedb, bytecode); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// The constructor of the new contract does not select a committee, which is
	// needed already to pick the proposer of the next block. A contract unable to
	// compute one would halt the chain, so the upgrade is rolled back instead.
	if err := c.callComputeCommittee(statedb, header, newAbi); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// save new abi in persistent, once node reset, it load from persistent level db.
	if err := rawdb.PutKeyValue(c.db, AutonityABIKey, []byte(newAbi)); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}

	// upgrade c.ContractStateStore too right after the contract upgrade successfully.
	if err := c.upgradeAbiCache(newAbi); err != nil {
		statedb.RevertToSnapshot(snapshot)
		return err
	}
	log.Info("Autonity Contract upgrade success")
	return nil
}

func (c *AutonityContract) CallContractFunc(statedb *state.StateDB, header *types.Header, packedArgs []byte) ([]byte, error) {
	return c.EVMContract.CallContractFunc(statedb, header, AutonityContractAddress, packedArgs)
}

func (c *AutonityContract) CallContractFuncAs(statedb *state.StateDB, header *types.Header, origin common.Address, packedArgs []byte) ([]byte, error) {
	return c.EVMContract.CallContractFuncAs(statedb, header, AutonityContractAddress, origin, packedArgs)
}

func (c *EVMContract) upgradeAbiCache(newAbi string) error {
	c.Lock()
	defer c.Unlock()
	newABI, err := abi.JSON(strings.NewReader(newAbi))
	if err != nil {
		return err
	}
	c.contractABI = &newABI
	return nil
}

// ABI returns the current autonity contract's ABI
func (c *EVMContract) ABI() *abi.ABI {
	return c.contractABI
}

func (c *EVMContract) DeployContractWithValue(header *types.Header, origin common.Address, statedb *state.StateDB, bytecode []byte, value *big.Int, args ...interface{}) error {
	constructorParams, err := c.contractABI.Pack("", args...)
	if err != nil {
		log.Error("contractABI.Pack returns err", "err", err)
		return err
	}

	data := append(bytecode, constructorParams...)
	gas := uint64(0xFFFFFFFF)

	evm := c.evmProvider(header, origin, statedb)

	_, _, _, vmerr := evm.Create(vm.AccountRef(DeployerAddress), data, gas, value, false)
	if vmerr != nil {
		log.Error("evm.Create failed", "err", vmerr)
		return vmerr
	}

	return nil
}

func (c *EVMContract) DeployContract(header *types.Header, origin common.Address, statedb *state.StateDB, bytecode []byte, args ...interface{}) error {
	return c.DeployContractWithValue(header, origin, statedb, bytecode, new(big.Int).SetUint64(0x00), args...)
}

type OracleContract struct {
	EVMContract
}

type AccountabilityContract struct {
	EVMContract
}

type ACUContract struct {
	EVMContract
}

type SupplyControlContract struct {
	EVMContract
}

type StabilizationContract struct {
	EVMContract
}

func NewGenesisEVMContract(genesisEvmProvider GenesisEVMProvider, statedb *state.StateDB, db ethdb.Database, chainConfig *params.ChainConfig) (*GenesisEVMContracts, error) {
	autonityAbi, err := autonityABI(chainConfig.AutonityContractConfig)
	if err != nil {
		return nil, err
	}
	evmProvider := func(header *types.Header, origin common.Address, statedb *state.StateDB) *vm.EVM {
		if header != nil {
			panic("genesis evm provider must use nil header")
		}
		return genesisEvmProvider(statedb)
	}
	return &GenesisEVMContracts{
		AutonityContract: AutonityContract{
			EVMContract: EVMContract{
				evmProvider: evmProvider,
				contractABI: autonityAbi,
				db:          db,
				chainConfig: chainConfig,
			},
			proposers: make(map[uint64]map[int64]common.Address),
		},
		AccountabilityContract: AccountabilityContract{
			EVMContract: EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.AccountabilityAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		OracleContract: OracleContract{
			EVMContract: EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.OracleAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		ACUContract: ACUContract{
			EVMContract: EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.ACUAbi,
				db:          db,
				chainConfig: chainConfig,
			}},
		SupplyControlContract: SupplyControlContract{
			EVMContract: EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.SupplyControlAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		StabilizationContract: StabilizationContract{
			EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.StabilizationAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		statedb: statedb,
	}, nil
}

type GenesisEVMContracts struct {
	AutonityContract
	AccountabilityContract
	OracleContract
	ACUContract
	SupplyControlContract
	StabilizationContract

	statedb *state.StateDB
}

func (c *GenesisEVMContracts) DeployAutonityContract(bytecode []byte, validators []AutonityValidator, config AutonityConfig) error {
	return c.AutonityContract.DeployContract(nil, DeployerAddress, c.statedb, bytecode, validators, config)
}

func (c *GenesisEVMContracts) DeployAccountabilityContract(autonityAddress common.Address, config AccountabilityConfig, bytecode []byte) error {
	return c.AccountabilityContract.DeployContract(nil, DeployerAddress, c.statedb, bytecode, autonityAddress, config)
}

func (c *GenesisEVMContracts) Mint(address common.Address, amount *big.Int) error {
	return c.AutonityContract.Mint(nil, c.statedb, address, amount)
}

func (c *GenesisEVMContracts) Bond(from common.Address, validatorAddress common.Address, amount *big.Int) error {
	return c.AutonityContract.Bond(nil, c.statedb, from, validatorAddress, amount)
}

func (c *GenesisEVMContracts) FinalizeInitialization() error {
	return c.AutonityContract.FinalizeInitialization(nil, c.statedb)
}

func (c *GenesisEVMContracts) DeployOracleContract(
	voters []common.Address,
	autonityAddress common.Address,
	operator common.Address,
	symbols []string,
	votePeriod *big.Int,
	bytecode []byte,
) error {
	return c.OracleContract.DeployContract(nil, DeployerAddress, c.statedb, bytecode, voters, autonityAddress, operator, symbols, votePeriod)
}

func (c *GenesisEVMContracts) DeployACUContract(
	symbols []string,
	quantities []*big.Int,
	scale *big.Int,
	autonity common.Address,
	operator common.Address,
	oracle common.Address,
	bytecode []byte,
) error {
	return c.ACUContract.DeployContract(nil, DeployerAddress, c.statedb, bytecode, symbols, quantities, scale, autonity, operator, oracle)
}

func (c *GenesisEVMContracts) DeploySupplyControlContract(autonity common.Address, operator common.Address, stabilizationContract common.Address, bytecode []byte, value *big.Int) error {
	return c.SupplyControlContract.DeployContractWithValue(nil, DeployerAddress, c.statedb, bytecode, value, autonity, operator, stabilizationContract)
}

func (c *GenesisEVMContracts) AddBalance(address common.Address, value *big.Int) {
	c.statedb.AddBalance(address, value, big.NewInt(0)) // block 0: the contracts are deployed at genesis
}

func (c *GenesisEVMContracts) DeployStabilizationContract(
	stabilizationConfig StabilizationConfig,
	autonity common.Address,
	operator common.Address,
	oracle common.Address,
	supplyControl common.Address,
	collateral common.Address,
	bytecode []byte,
) error {
	return c.StabilizationContract.DeployContract(nil, DeployerAddress, c.statedb, bytecode, stabilizationConfig, autonity, operator, oracle, supplyControl, collateral)
}
