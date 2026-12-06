package autonity_tendermint_0130

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

// "soft minimum" cache size for the proposer cache.
// "soft minimum" because we can have less entries in it, but once we reach `thresholdSize` we want to keep having at least `thresholdSize`.
// ensure it is >= accountability.accountabilityHeightRange to ensure reduced performance overhead in case of old proposal spamming
const thresholdSize = 256

var (
	AutonityABIKey = []byte("ABISPEC")
)

// Errors
var (
	ErrAutonityContract = errors.New("could not call Autonity contract")
	ErrWrongParameter   = errors.New("wrong parameter")
	ErrNoAutonityConfig = errors.New("autonity section missing from genesis")
)

// EVMProvider provides a new evm. This allows us to decouple the contract from *core.blockchain which is required to build a new evm.
type EVMProvider func(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM

// GenesisEVMProvider returns new, preconfigured EVM. Useful for genesis EVMs which depends on fixed set of parameters
// which can be closed in this function
type GenesisEVMProvider func(statedb vm.StateDB) *vm.EVM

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

	proposers map[uint64]map[int64]common.Address // map[height][round] --> proposer
}

type ProtocolContracts struct {
	*AutonityContract
	*Accountability
}

// NewProtocolContracts binds the protocol contracts of a chain. Autonity 0.13.0 also keeps the minimum base
// fee in a cache fed by the events of the contract: go-smilo reads it from the state (London is off, and a
// transaction pool and the state transition have the state at hand), so there is no cache.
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
		accountabilityContract, _ = NewAccountability(params.AccountabilityContractAddress, contractBackend)
	}

	contract := ProtocolContracts{
		AutonityContract: &AutonityContract{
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

// CommitteeEnodes gives the enodes of the committee: the endpoints of the eth protocol, or with asACN the
// endpoints of the consensus network.
func (c *AutonityContract) CommitteeEnodes(block *types.Block, db vm.StateDB, asACN bool) (*types.Nodes, error) {
	return c.callGetCommitteeEnodes(db, block.Header(), asACN)
}

// Committee gives the committee of the state at the header.
func (c *AutonityContract) Committee(header *types.Header, db vm.StateDB) ([]types.CommitteeMember, error) {
	return c.callGetCommittee(db, header)
}

// ValidatorEnodes gives the enodes of the validators (the whole set, not only the committee: a validator
// outside of the committee has to stay connected to follow the chain). go-smilo's network permissioning
// (--permissioned) takes them as its whitelist; Autonity 0.10.1 removed the permissioning, go-smilo keeps it.
func (c *AutonityContract) ValidatorEnodes(db vm.StateDB, header *types.Header) (*types.Nodes, error) {
	return c.callGetValidatorEnodes(db, header)
}

func (c *AutonityContract) MinimumBaseFee(block *types.Header, db vm.StateDB) (uint64, error) {
	if block.Number.Uint64() <= 1 {
		return c.chainConfig.AutonityContractConfig.MinBaseFee, nil
	}
	return c.callGetMinimumBaseFee(db, block)
}

func (c *AutonityContract) EpochPeriod(block *types.Header, db vm.StateDB) (*big.Int, error) {
	if block.Number.Uint64() <= 1 {
		return new(big.Int).SetUint64(c.chainConfig.AutonityContractConfig.EpochPeriod), nil
	}
	return c.callGetEpochPeriod(db, block)
}

func (c *AutonityContract) Proposer(header *types.Header, _ vm.StateDB, height uint64, round int64) (proposer common.Address) {
	c.Lock()
	defer c.Unlock()

	needsTrimming := false

	_, ok := c.proposers[height]
	if !ok {
		c.proposers[height] = make(map[int64]common.Address)
		needsTrimming = true // cannot trim here, we might delete the entry we just created if it is for a very old height
	}

	proposer, ok = c.proposers[height][round]
	if !ok {
		proposer = c.electProposer(header, height, round)
		c.proposers[height][round] = proposer
	}

	if needsTrimming {
		// since the chain monotonically grows towards higher heights, we can use the latest buffered height to trim the cache
		// NOTE: this is not 100% accurate because we could be computing Proposer for a very old height. But it works anyways.
		c.trimProposerCache(height)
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

/* the Proposer election function is called from core and from the fault detector.
*
* Core calls it only on current height messages, therefore we don't need to retain old (h,r) proposers for it
* note that it is still good to have a cache for current height, because core will call multiple times the Proposer function for the same (h,r)
*
* The fault detector calls it when checking a proposal and when validating an InvalidProposer fault. For the proposal checking, we will accepts messages that
* are in [currentHeight - accountability.accountabilityHeightRange, currentHeight]. However, I think that it will be rare to process old messages, unless there is
* a malicious peer which is spamming old height messages.
* For proof validation instead, there is no height boundary (could be a proof for a very old height).
 */
func (c *AutonityContract) trimProposerCache(height uint64) {
	// we trim the cache only when the size is double `thresholdSize`
	if height <= thresholdSize*2 || len(c.proposers) <= thresholdSize*2 {
		return
	}

	for h := range c.proposers {
		if h < height-thresholdSize {
			delete(c.proposers, h)
		}
	}
}

func (c *AutonityContract) FinalizeAndGetCommittee(header *types.Header, statedb vm.StateDB) (types.Committee, *types.Receipt, error) {
	if header.Number.Uint64() == 0 {
		return nil, nil, nil
	}

	log.Debug("Finalizing block",
		"balance", statedb.GetBalance(params.AutonityContractAddress),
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

func (c *AutonityContract) upgradeAutonityContract(statedb vm.StateDB, header *types.Header) error {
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

func (c *AutonityContract) CallContractFunc(statedb vm.StateDB, header *types.Header, packedArgs []byte) ([]byte, error) {
	packedResult, _, err := c.EVMContract.CallContractFunc(statedb, header, params.AutonityContractAddress, packedArgs)
	return packedResult, err
}

func (c *AutonityContract) CallContractFuncAs(statedb vm.StateDB, header *types.Header, origin common.Address, packedArgs []byte) ([]byte, error) {
	return c.EVMContract.CallContractFuncAs(statedb, header, params.AutonityContractAddress, origin, packedArgs)
}

func (c *NonStakableVestingContract) CallContractFuncAs(statedb vm.StateDB, header *types.Header, origin common.Address, packedArgs []byte) ([]byte, error) {
	return c.EVMContract.CallContractFuncAs(statedb, header, params.NonStakableVestingContractAddress, origin, packedArgs)
}

func (c *StakableVestingContract) CallContractFuncAs(statedb vm.StateDB, header *types.Header, origin common.Address, packedArgs []byte) ([]byte, error) {
	return c.EVMContract.CallContractFuncAs(statedb, header, params.StakableVestingContractAddress, origin, packedArgs)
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

func (c *EVMContract) DeployContractWithValue(header *types.Header, origin common.Address, statedb vm.StateDB, bytecode []byte, value *big.Int, args ...interface{}) error {
	constructorParams, err := c.contractABI.Pack("", args...)
	if err != nil {
		log.Error("contractABI.Pack returns err", "err", err)
		return err
	}

	data := append(bytecode, constructorParams...)
	gas := uint64(0xFFFFFFFF)

	evm := c.evmProvider(header, origin, statedb)

	_, _, _, vmerr := evm.Create(vm.AccountRef(params.DeployerAddress), data, gas, value, false)
	if vmerr != nil {
		log.Error("evm.Create failed", "err", vmerr)
		return vmerr
	}

	return nil
}

func (c *EVMContract) DeployContract(header *types.Header, origin common.Address, statedb vm.StateDB, bytecode []byte, args ...interface{}) error {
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

type UpgradeManagerContract struct {
	EVMContract
}

type InflationControllerContract struct {
	EVMContract
}

type StakableVestingContract struct {
	EVMContract
}

type NonStakableVestingContract struct {
	EVMContract
}

func NewGenesisEVMContract(genesisEvmProvider GenesisEVMProvider, statedb vm.StateDB, db ethdb.Database, chainConfig *params.ChainConfig) (*GenesisEVMContracts, error) {
	autonityAbi, err := autonityABI(chainConfig.AutonityContractConfig)
	if err != nil {
		return nil, err
	}
	evmProvider := func(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM {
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
		UpgradeManagerContract: UpgradeManagerContract{
			EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.UpgradeManagerAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		InflationControllerContract: InflationControllerContract{
			EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.InflationControllerAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		StakableVestingContract: StakableVestingContract{
			EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.StakableVestingAbi,
				db:          db,
				chainConfig: chainConfig,
			},
		},
		NonStakableVestingContract: NonStakableVestingContract{
			EVMContract{
				evmProvider: evmProvider,
				contractABI: &generated.NonStakableVestingAbi,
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
	UpgradeManagerContract
	InflationControllerContract
	StakableVestingContract
	NonStakableVestingContract

	statedb vm.StateDB
}

func (c *GenesisEVMContracts) DeployAutonityContract(bytecode []byte, validators []AutonityValidator, config AutonityConfig) error {
	return c.AutonityContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, validators, config)
}

func (c *GenesisEVMContracts) DeployAccountabilityContract(autonityAddress common.Address, config AccountabilityConfig, bytecode []byte) error {
	return c.AccountabilityContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, autonityAddress, config)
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
	return c.OracleContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, voters, autonityAddress, operator, symbols, votePeriod)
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
	return c.ACUContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, symbols, quantities, scale, autonity, operator, oracle)
}

func (c *GenesisEVMContracts) DeploySupplyControlContract(autonity common.Address, operator common.Address, stabilizationContract common.Address, bytecode []byte, value *big.Int) error {
	return c.SupplyControlContract.DeployContractWithValue(nil, params.DeployerAddress, c.statedb, bytecode, value, autonity, operator, stabilizationContract)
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
	return c.StabilizationContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, stabilizationConfig, autonity, operator, oracle, supplyControl, collateral)
}

func (c *GenesisEVMContracts) DeployUpgradeManagerContract(autonityAddress common.Address, operatorAddress common.Address, bytecode []byte) error {
	return c.UpgradeManagerContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, autonityAddress, operatorAddress)
}

func (c *GenesisEVMContracts) DeployInflationControllerContract(bytecode []byte, param InflationControllerParams) error {
	return c.InflationControllerContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, param)
}

func (c *GenesisEVMContracts) DeployStakableVestingContract(bytecode []byte, autonityContract, operator common.Address) error {
	return c.StakableVestingContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, autonityContract, operator)
}

func (c *GenesisEVMContracts) SetStakableTotalNominal(totalNominal *big.Int) error {
	return c.StakableVestingContract.SetTotalNominal(nil, c.statedb, totalNominal)
}

func (c *GenesisEVMContracts) NewStakableContract(contract params.StakableVestingData) error {
	return c.StakableVestingContract.NewContract(nil, c.statedb, contract)
}

func (c *GenesisEVMContracts) DeployNonStakableVestingContract(bytecode []byte, autonityContract, operator common.Address) error {
	return c.NonStakableVestingContract.DeployContract(nil, params.DeployerAddress, c.statedb, bytecode, autonityContract, operator)
}

func (c *GenesisEVMContracts) SetNonStakableTotalNominal(totalNominal *big.Int) error {
	return c.NonStakableVestingContract.SetTotalNominal(nil, c.statedb, totalNominal)
}

func (c *GenesisEVMContracts) SetMaxAllowedDuration(maxAllowedDuration *big.Int) error {
	return c.NonStakableVestingContract.SetMaxAllowedDuration(nil, c.statedb, maxAllowedDuration)
}

func (c *GenesisEVMContracts) CreateNonStakableSchedule(schedule params.NonStakableSchedule) error {
	return c.NonStakableVestingContract.CreateSchedule(nil, c.statedb, schedule)
}

func (c *GenesisEVMContracts) NewNonStakableContract(contract params.NonStakableVestingData) error {
	return c.NonStakableVestingContract.NewContract(nil, c.statedb, contract)
}
