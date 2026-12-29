// Copyright 2014 The go-ethereum Authors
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
	"encoding/json"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"sort"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"

	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb/hashdb"
)

//go:generate go run github.com/fjl/gencodec -type Genesis -field-override genesisSpecMarshaling -out gen_genesis.go

var errGenesisNoConfig = errors.New("genesis has no chain configuration")

//var errGenesisBadWhitelist = errors.New("whitelist badly formatted")

// DefaultCustomTransactionSizeLimit is the maximum size of a transaction in KB when the genesis does not set one.
const DefaultCustomTransactionSizeLimit = 32

// Deprecated: use types.Account instead.
type GenesisAccount = types.Account

// Deprecated: use types.GenesisAlloc instead.
type GenesisAlloc = types.GenesisAlloc

// Genesis specifies the header fields, state of a genesis block. It also defines hard
// fork switch-over blocks through the chain configuration.
type Genesis struct {
	Config     *params.ChainConfig `json:"config"`
	Nonce      uint64              `json:"nonce"`
	Timestamp  uint64              `json:"timestamp"`
	ExtraData  []byte              `json:"extraData"`
	GasLimit   uint64              `json:"gasLimit"   gencodec:"required"`
	Difficulty *big.Int            `json:"difficulty" gencodec:"required"`
	Mixhash    common.Hash         `json:"mixHash"`
	Coinbase   common.Address      `json:"coinbase"`
	Alloc      types.GenesisAlloc  `json:"alloc"      gencodec:"required"`

	// These fields are used for consensus tests. Please don't use them
	// in actual genesis blocks.
	Number     uint64      `json:"number"`
	GasUsed    uint64      `json:"gasUsed"`
	ParentHash common.Hash `json:"parentHash"`
	BaseFee    *big.Int    `json:"baseFeePerGas"`

	// EIP-4844 fields, set in the genesis block only when the Cancun fork is active at its time
	ExcessBlobGas *uint64 `json:"excessBlobGas"`
	BlobGasUsed   *uint64 `json:"blobGasUsed"`

	mu sync.RWMutex
}

// genesisBonds gives what the Autonity contract mints and bonds at genesis: the stake token (Newton) balance
// of the accounts and what they bond to which validator.
//
// A map has no order, and the contract must end up in the same state on every node: the accounts and the validators
// each account bonds to are sorted by address (Autonity 0.14.0).
func genesisBonds(ga types.GenesisAlloc) autonity_tendermint_0130.GenesisBonds {
	ret := make(autonity_tendermint_0130.GenesisBonds, 0, len(ga))
	for addr, alloc := range ga {
		delegations := make([]autonity_tendermint_0130.Delegation, 0, len(alloc.Bonds))
		for validator, amount := range alloc.Bonds {
			delegations = append(delegations, autonity_tendermint_0130.Delegation{Validator: validator, Amount: amount})
		}
		sort.Slice(delegations, func(i, j int) bool {
			return delegations[i].Validator.String() < delegations[j].Validator.String()
		})
		ret = append(ret, autonity_tendermint_0130.GenesisBond{
			Staker:        addr,
			NewtonBalance: alloc.NewtonBalance,
			Bonds:         delegations,
		})
	}
	sort.Slice(ret, func(i, j int) bool {
		return ret[i].Staker.String() < ret[j].Staker.String()
	})
	return ret
}

// writeAlloc writes the json marshaled genesis state into database
// with the given block hash as the unique identifier.
func writeAlloc(ga *types.GenesisAlloc, db ethdb.KeyValueWriter, hash common.Hash) error {
	blob, err := json.Marshal(ga)
	if err != nil {
		return err
	}
	rawdb.WriteGenesisStateSpec(db, hash, blob)
	return nil
}

// CommitGenesisState loads the stored genesis allocation with the given block hash and commits the genesis state
// into the given database handler. The state of a Tendermint chain holds the protocol contracts which the genesis
// deploys, and not only the allocation: the genesis is built again from the stored header, the stored chain
// config and the allocation, and the state root has to be the one of the stored genesis block.
func CommitGenesisState(db ethdb.Database, triedb *triedb.Database, hash common.Hash) error {
	alloc, err := getGenesisState(db, hash)
	if err != nil {
		return err
	}
	if alloc == nil {
		return errors.New("not found")
	}
	header := rawdb.ReadHeader(db, hash, 0)
	if header == nil {
		return errors.New("the genesis header is missing")
	}
	config := rawdb.ReadChainConfig(db, hash)
	if config == nil {
		return errors.New("the genesis chain config is missing")
	}
	genesis := &Genesis{
		Config:     config,
		Nonce:      header.Nonce.Uint64(),
		Timestamp:  header.Time,
		ExtraData:  header.Extra,
		GasLimit:   header.GasLimit,
		Difficulty: header.Difficulty,
		Mixhash:    header.MixDigest,
		Coinbase:   header.Coinbase,
		Alloc:      alloc,
		GasUsed:    header.GasUsed,
		ParentHash: header.ParentHash,
		BaseFee:    header.BaseFee,

		ExcessBlobGas: header.ExcessBlobGas,
		BlobGasUsed:   header.BlobGasUsed,
	}
	block, err := genesis.toBlock(db, triedb)
	if err != nil {
		return err
	}
	if block.Root() != header.Root {
		return fmt.Errorf("the genesis state of the stored allocation has the root %x, the stored genesis block has %x", block.Root(), header.Root)
	}
	return nil
}

func getGenesisState(db ethdb.Database, blockhash common.Hash) (alloc types.GenesisAlloc, err error) {
	blob := rawdb.ReadGenesisStateSpec(db, blockhash)
	if len(blob) != 0 {
		if err := alloc.UnmarshalJSON(blob); err != nil {
			return nil, err
		}

		return alloc, nil
	}

	// Genesis allocation is missing and there are several possibilities:
	// the node is legacy which doesn't persist the genesis allocation or
	// the persisted allocation is just lost.
	// - supported networks(mainnet, testnets), recover with defined allocations
	// - private network, can't recover
	var genesis *Genesis
	switch blockhash {
	case params.MainnetGenesisHash:
		genesis = DefaultGenesisBlock()
	case params.RinkebyGenesisHash:
		genesis = DefaultRinkebyGenesisBlock()
	case params.GoerliGenesisHash:
		genesis = DefaultGoerliGenesisBlock()
	case params.ClassicGenesisHash:
		genesis = DefaultClassicGenesisBlock()
	case params.MordorGenesisHash:
		genesis = DefaultMordorGenesisBlock()
	}
	if genesis != nil {
		return genesis.Alloc, nil
	}

	return nil, nil
}

// field type overrides for gencodec
type genesisSpecMarshaling struct {
	Nonce         math.HexOrDecimal64
	Timestamp     math.HexOrDecimal64
	ExtraData     hexutil.Bytes
	GasLimit      math.HexOrDecimal64
	GasUsed       math.HexOrDecimal64
	Number        math.HexOrDecimal64
	Difficulty    *math.HexOrDecimal256
	Alloc         map[common.UnprefixedAddress]types.Account
	BaseFee       *math.HexOrDecimal256
	ExcessBlobGas *math.HexOrDecimal64
	BlobGasUsed   *math.HexOrDecimal64

	Committee    []common.UnprefixedAddress
	VotingPowers []math.HexOrDecimal64
}

// GenesisMismatchError is raised when trying to overwrite an existing
// genesis block with an incompatible one.
type GenesisMismatchError struct {
	Stored, New common.Hash
}

func (e *GenesisMismatchError) Error() string {
	return fmt.Sprintf("database contains incompatible genesis (have %x, new %x)", e.Stored, e.New)
}

// SetupGenesisBlock writes or updates the genesis block in db.
// The block that will be used is:
//
//	                     genesis == nil       genesis != nil
//	                  +------------------------------------------
//	db has no genesis |  main-net default  |  genesis
//	db has genesis    |  from DB           |  genesis (if compatible)
//
// The stored chain configuration will be updated if it is compatible (i.e. does not
// specify a fork block below the local head block). In case of a conflict, the
// error is a *params.ConfigCompatError and the new, unwritten config is returned.
//
// The returned chain configuration is never nil.
func SetupGenesisBlock(db ethdb.Database, triedb *triedb.Database, genesis *Genesis) (*params.ChainConfig, common.Hash, error) {
	return SetupGenesisBlockWithOverride(db, triedb, genesis, nil)
}

// ChainOverrides are the fork switches which the node operator gives on the command line.
type ChainOverrides struct {
	OverrideLondon *big.Int
	OverrideCancun *uint64
	OverridePrague *uint64
}

// apply sets the overrides in the chain configuration.
func (o *ChainOverrides) apply(config *params.ChainConfig) {
	if o == nil || config == nil {
		return
	}
	if o.OverrideLondon != nil {
		config.LondonBlock = o.OverrideLondon
	}
	if o.OverrideCancun != nil {
		config.CancunTime = o.OverrideCancun
	}
	if o.OverridePrague != nil {
		config.PragueTime = o.OverridePrague
	}
}

func SetupGenesisBlockWithOverride(db ethdb.Database, triedb *triedb.Database, genesis *Genesis, overrides *ChainOverrides) (*params.ChainConfig, common.Hash, error) {
	if genesis != nil && genesis.Config == nil {
		return params.AllEthashProtocolChanges, common.Hash{}, errGenesisNoConfig
	}

	// Just commit the new block if there is no stored genesis block.
	stored := rawdb.ReadCanonicalHash(db, 0)
	if (stored == common.Hash{}) {
		if genesis == nil {
			log.Info("Writing default main-net genesis block")
			genesis = DefaultGenesisBlock()
		} else {
			log.Info("Writing custom genesis block")
		}

		// Set default transaction size limit if not set in genesis
		if genesis.Config.CustomTransactionSizeLimit == 0 {
			genesis.Config.CustomTransactionSizeLimit = DefaultCustomTransactionSizeLimit
		}

		// Check transaction size limit and max contract code size
		err := genesis.Config.IsValid()
		if err != nil {
			return genesis.Config, common.Hash{}, err
		}

		// /Quorum

		overrides.apply(genesis.Config)
		block, err := genesis.Commit(db, triedb)
		if err != nil {
			return genesis.Config, common.Hash{}, err
		}
		log.Info("********** genesis **********", "hash", block.Hash(), "epoch", block.Header().Epoch)

		return genesis.Config, block.Hash(), nil
	}
	// The genesis block is present(perhaps in ancient database) while the
	// state database is not initialized yet. It can happen that the node
	// is initialized with an external ancient store. Commit genesis state
	// in this case.
	header := rawdb.ReadHeader(db, stored, 0)
	if header.Root != types.EmptyRootHash && !triedb.Initialized(header.Root) {
		if genesis == nil {
			genesis = DefaultGenesisBlock()
		}
		overrides.apply(genesis.Config)
		// Ensure the stored genesis matches with the given one.
		hash := genesis.ToBlock(nil).Hash()
		if hash != stored {
			log.Error("Error when ensuring the stored genesis matches with the given one.", "stored", stored, "new", hash)
			return genesis.Config, hash, &GenesisMismatchError{stored, hash}
		}
		block, err := genesis.Commit(db, triedb)
		if err != nil {
			return genesis.Config, hash, err
		}
		return genesis.Config, block.Hash(), nil
	}
	// Check whether the genesis block is already written.
	if genesis != nil {
		overrides.apply(genesis.Config)
		hash := genesis.ToBlock(nil).Hash()
		if hash != stored {
			log.Error("Error when checking whether the genesis block is already written.", "stored", stored, "new", hash)
			return genesis.Config, hash, &GenesisMismatchError{stored, hash}
		}
	}
	// Get the existing chain configuration.
	newcfg := genesis.configOrDefault(stored)
	overrides.apply(newcfg)
	if genesis == nil {
		// no genesis given: the chain is the stored one, and so is the encoding of its accounts
		if storedcfg := rawdb.ReadChainConfig(db, stored); storedcfg != nil {
			applyAccountEncoding(storedcfg)
		}
	}
	if err := newcfg.CheckConfigForkOrder(); err != nil {
		return newcfg, common.Hash{}, err
	}
	storedcfg := rawdb.ReadChainConfig(db, stored)
	if storedcfg == nil {
		log.Warn("Found genesis block without chain config")
		rawdb.WriteChainConfig(db, stored, newcfg)
		return newcfg, stored, nil
	}
	// Special case: if a private network is being used (no genesis and also no
	// mainnet hash in the database), we must not apply the `configOrDefault`
	// chain config as that would be AllProtocolChanges (applying any new fork
	// on top of an existing private network genesis block). In that case, only
	// apply the overrides.
	if genesis == nil && stored != params.MainnetGenesisHash {
		newcfg = storedcfg
		overrides.apply(newcfg)
	}
	// Check config compatibility and write the config. Compatibility errors
	// are returned to the caller unless we're already at block zero.
	headHash := rawdb.ReadHeadHeaderHash(db)
	height, ok := rawdb.ReadHeaderNumber(db, headHash)
	if !ok {
		return newcfg, stored, fmt.Errorf("missing block number for head header hash")
	}
	head := rawdb.ReadHeader(db, headHash, height)
	if head == nil {
		return newcfg, stored, fmt.Errorf("missing head header")
	}
	if height != 0 && (storedcfg.ZBFT != nil || newcfg.ZBFT != nil) {
		// the parameters of a ZBFT chain which has blocks can not change (the recovery forks have their own rule in CheckCompatible)
		if err := storedcfg.ZBFT.CheckChange(newcfg.ZBFT); err != nil {
			return newcfg, stored, err
		}
	}
	if height != 0 {
		// the BLS keys of Jolteon and chained HotStuff are of the genesis: a node which is given others does not start
		if err := storedcfg.CheckChainedBLSChange(newcfg); err != nil {
			return newcfg, stored, err
		}
		// so are the validator votes of the chain
		if err := storedcfg.CheckChainedVotingChange(newcfg); err != nil {
			return newcfg, stored, err
		}
		// and the leader reputation
		if err := storedcfg.CheckLeaderReputationChange(newcfg); err != nil {
			return newcfg, stored, err
		}
	}
	compatErr := storedcfg.CheckCompatible(newcfg, height, head.Time, GetIsSmiloEIP155Activated(db))
	if compatErr != nil && ((height != 0 && compatErr.RewindToBlock != 0) || (head.Time != 0 && compatErr.RewindToTime != 0)) {
		return newcfg, stored, compatErr
	}

	log.Info("&*&*&*&*& GENESIS, ", "newcfg", newcfg)
	rawdb.WriteChainConfig(db, stored, newcfg)
	return newcfg, stored, nil
}

var smiloEIP155ActivatedPrefix = []byte("smilo155active")

// DatabaseReader wraps the Get method of a backing data store.
type DatabaseReader interface {
	Get(key []byte) (value []byte, err error)
}

// WriteSmiloEIP155Activation writes a flag to the database saying EIP155 HF is enforced
func WriteSmiloEIP155Activation(db ethdb.KeyValueWriter) error {
	return db.Put(smiloEIP155ActivatedPrefix, []byte{1})
}

// returns whether we have a chain configuration that can't be updated
// after the EIP155 HF has happened
func GetIsSmiloEIP155Activated(db DatabaseReader) bool {
	data, _ := db.Get(smiloEIP155ActivatedPrefix)
	return len(data) == 1
}

func (g *Genesis) configOrDefault(ghash common.Hash) *params.ChainConfig {
	switch {
	case g != nil:
		return g.Config
	case ghash == params.MainnetGenesisHash:
		return params.MainnetChainConfig
	case ghash == params.TestnetGenesisHash:
		return params.TestnetChainConfig
	case ghash == params.RinkebyGenesisHash:
		return params.RinkebyChainConfig
	case ghash == params.GoerliGenesisHash:
		return params.GoerliChainConfig
	case ghash == params.ClassicGenesisHash:
		return params.NewClassicChainConfig()
	case ghash == params.MordorGenesisHash:
		return params.NewMordorChainConfig()
	default:
		return params.AllEthashProtocolChanges
	}
}

// ToBlock creates the genesis block and writes state of a genesis specification
// to the given database (or discards it if nil). It panics if the specification
// cannot be turned into a block, use Commit to get the error instead.
func (g *Genesis) ToBlock(db ethdb.Database) *types.Block {
	block, err := g.toBlock(db, nil)
	if err != nil {
		panic(err)
	}
	return block
}

// applyAccountEncoding sets the encoding of the accounts of the process to the one of the chain: SmiloPay accounts
// of go-smilo, or the four fields of Ethereum when the chain has no SmiloPay (params.ChainConfig.NoSmiloPay).
func applyAccountEncoding(config *params.ChainConfig) {
	types.SetPlainAccounts(config.SmiloPayOff())
}

// usesTendermintAutonity reports whether the genesis block has to be built with
// the Tendermint committee and the Autonity Contract deployed in its state.
func (g *Genesis) usesTendermintAutonity() bool {
	return g.Config != nil && g.Config.Tendermint != nil && g.Config.AutonityContractConfig != nil
}

// toBlock builds the genesis block and writes its state into the given trie database (the one of the chain:
// the state scheme is the one of that database). When it is nil, a trie database of the hash scheme over db
// is used.
func (g *Genesis) toBlock(db ethdb.Database, tdb *triedb.Database) (*types.Block, error) {
	// the state root of the genesis block depends on the encoding of the accounts
	applyAccountEncoding(g.Config)
	// The Tendermint genesis (committee, difficulty, mix digest and contract) is
	// derived here so that every caller computes the same genesis hash.
	if g.usesTendermintAutonity() {
		// The contract uses opcodes of the Istanbul fork. Without it the genesis
		// would be accepted but no block could ever be finalized.
		if !g.Config.IsIstanbul(new(big.Int).SetUint64(g.Number)) {
			return nil, errors.New(`the autonity contract of tendermint chains requires "istanbulBlock": 0 in the genesis config`)
		}
		if err := g.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint); err != nil {
			return nil, fmt.Errorf("invalid autonity contract config: %v", err)
		}
		g.Config.SetDefaults()
		if err := g.Config.PrepareProtocolContracts(); err != nil {
			return nil, fmt.Errorf("invalid protocol contracts config: %w", err)
		}
		if err := g.SetBFT(); err != nil {
			return nil, err
		}
	}

	if g.usesZBFT() {
		if err := g.Config.CheckZBFT(); err != nil {
			return nil, err
		}
		if err := g.SetBFT(); err != nil {
			return nil, err
		}
	}

	if db == nil {
		db = rawdb.NewMemoryDatabase()
	}
	// the preimages of the genesis accounts are saved, as they are for the later blocks (go-ethereum 1.10.22)
	var sdb state.Database
	if tdb != nil {
		sdb = state.NewDatabase(tdb, nil)
	} else {
		sdb = state.NewDatabase(triedb.NewDatabase(db, &triedb.Config{Preimages: true, HashDB: hashdb.Defaults}), nil)
	}
	statedb, err := state.New(types.EmptyRootHash, sdb)
	if err != nil {
		panic(err)
	}
	for addr, account := range g.Alloc {
		if account.Balance != nil {
			statedb.AddBalance(addr, uint256.MustFromBig(account.Balance), big.NewInt(0), tracing.BalanceIncreaseGenesisBalance)
		}
		statedb.SetCode(addr, account.Code)
		statedb.SetNonce(addr, account.Nonce)
		for key, value := range account.Storage {
			statedb.SetState(addr, key, value)
		}
	}

	var epoch *types.Epoch
	if g.usesTendermintAutonity() {
		// the committee of the genesis block is the one which the contract selected, with the consensus
		// keys of its members
		committee, err := g.deployAutonityContract(statedb)
		if err != nil {
			return nil, err
		}
		epoch = &types.Epoch{
			Committee:          committee,
			PreviousEpochBlock: common.Big0,
			NextEpochBlock:     new(big.Int).SetUint64(g.Config.AutonityContractConfig.EpochPeriod),
			OmissionDelta:      new(big.Int).SetUint64(g.Config.OmissionAccountabilityConfig.Delta),
			Eip1559: &types.Eip1559Params{
				MinBaseFee:               new(big.Int).SetUint64(g.Config.AutonityContractConfig.MinBaseFee),
				BaseFeeChangeDenominator: new(big.Int).SetUint64(g.Config.AutonityContractConfig.BaseFeeChangeDenominator),
				ElasticityMultiplier:     new(big.Int).SetUint64(g.Config.AutonityContractConfig.ElasticityMultiplier),
				GasLimitBoundDivisor:     new(big.Int).SetUint64(g.Config.AutonityContractConfig.GasLimitBoundDivisor),
			},
		}
	}

	if g.usesZBFT() {
		// the stake of a ZBFT chain is in the state of the staking account, and the committee is made from it: no contract
		if err := g.initZBFTStaking(statedb); err != nil {
			return nil, err
		}
		committee, err := ZBFTCommitteeOf(statedb, g.Config, 1)
		if err != nil {
			return nil, err
		}
		epoch = ZBFTEpoch(g.Config.ZBFT, committee)
		if sp := ZBFTStakingParams(g.Config); sp.FaultsOn() {
			// the chain keeps the hash of the committee of each epoch for the proofs of the rules (staking/faults.go): the first epoch too
			seals := make([]common.Address, len(committee.Members))
			for i := range committee.Members {
				seals[i] = committee.Members[i].Address
			}
			staking.RecordCommittee(statedb, sp, 0, seals)
		}
	}

	root := statedb.IntermediateRoot(false)

	g.mu.RLock()
	diff := big.NewInt(0)
	if g.Difficulty == nil {
		diff.Set(params.GenesisDifficulty)
	} else {
		diff.Set(g.Difficulty)
	}
	g.mu.RUnlock()

	head := &types.Header{
		Number:     new(big.Int).SetUint64(g.Number),
		Nonce:      types.EncodeNonce(g.Nonce),
		Time:       g.Timestamp,
		ParentHash: g.ParentHash,
		Extra:      g.ExtraData,
		GasLimit:   g.GasLimit,
		GasUsed:    g.GasUsed,
		Difficulty: diff,
		MixDigest:  g.Mixhash,
		Coinbase:   g.Coinbase,
		Root:       root,
		Round:      0,
		Epoch:      epoch,
	}
	if g.GasLimit == 0 {
		head.GasLimit = params.GenesisGasLimit
	}
	// The base fee is in the header only with the London fork: upstream puts it there whenever the
	// genesis has one, which would change the hash of a genesis of go-smilo (no network has London).
	if g.Config != nil && g.Config.IsLondon(common.Big0) {
		if g.BaseFee != nil {
			head.BaseFee = g.BaseFee
		} else {
			head.BaseFee = new(big.Int).SetUint64(params.InitialBaseFee)
		}
	}
	// A genesis of a chain which has the Shanghai fork at its time has the (empty) withdrawals too.
	var withdrawals []*types.Withdrawal
	if conf := g.Config; conf != nil {
		num := big.NewInt(int64(g.Number))
		if conf.IsShanghai(num, g.Timestamp) {
			head.WithdrawalsHash = &types.EmptyWithdrawalsHash
			withdrawals = make([]*types.Withdrawal, 0)
		}
		if conf.IsCancun(num, g.Timestamp) {
			// EIP-4788: The parentBeaconBlockRoot of the genesis block is always
			// the zero hash. This is because the genesis block does not have a parent
			// by definition.
			head.ParentBeaconRoot = new(common.Hash)
			// EIP-4844 fields
			head.ExcessBlobGas = g.ExcessBlobGas
			head.BlobGasUsed = g.BlobGasUsed
			if head.ExcessBlobGas == nil {
				head.ExcessBlobGas = new(uint64)
			}
			if head.BlobGasUsed == nil {
				head.BlobGasUsed = new(uint64)
			}
		}
		if conf.IsPrague(num, g.Timestamp) {
			// EIP-7685: the genesis block has no requests
			head.RequestsHash = &types.EmptyRequestsHash
		}
	}
	statedb.Commit(0, false)
	statedb.Database().TrieDB().Commit(root, true)

	return types.NewBlock(head, &types.Body{Withdrawals: withdrawals}, nil, trie.NewStackTrie(nil)), nil
}

// deployAutonityContract deploys the system contracts of Tendermint chains (the Autonity contract and the
// Accountability, Oracle and ASM contracts) into the genesis state, and mints and bonds the stake of the
// genesis accounts.
func (g *Genesis) deployAutonityContract(statedb *state.StateDB) (*types.Committee, error) {
	// The contract rejects users without an enode, but only with a bare revert.
	for _, user := range g.Config.AutonityContractConfig.Users {
		if user.Enode == "" {
			return nil, fmt.Errorf("autonity contract user %s has no enode, one is required for every user", user.Address.Hex())
		}
	}
	evm := g.genesisEVM(statedb)
	if err := autonity_tendermint_0130.ExecuteGenesisSequence(g.Config, genesisBonds(g.Alloc), evm); err != nil {
		return nil, fmt.Errorf("cannot execute the genesis sequence: %w", err)
	}
	committee, err := autonity_tendermint_0130.CallGetCommittee(evm)
	if err != nil {
		return nil, fmt.Errorf("cannot retrieve genesis committee: %w", err)
	}
	return committee, nil
}

// genesisEVM is the EVM which deploys the protocol contracts in the genesis state.
func (g *Genesis) genesisEVM(statedb vm.StateDB) *vm.EVM {
	gasLimit := g.GasLimit
	if gasLimit == 0 {
		gasLimit = params.GenesisGasLimit
	}
	evmContext := vm.BlockContext{
		CanTransfer: CanTransfer,
		Transfer:    Transfer,
		GetHash:     func(n uint64) common.Hash { return common.Hash{} },
		Coinbase:    g.Coinbase,
		BlockNumber: big.NewInt(0),
		Time:        new(big.Int).SetUint64(g.Timestamp),
		GasLimit:    gasLimit,
		Difficulty:  g.Difficulty,

		ActivityProof:      nil,
		ActivityProofRound: 0,
	}
	txContext := vm.TxContext{
		Origin:   params.DeployerAddress,
		GasPrice: new(big.Int),
	}
	return vm.NewEVM(evmContext, txContext, statedb, statedb, g.Config, vm.Config{})
}

// Commit writes the block and state of a genesis specification to the database.
// The block is committed as the canonical head block.
func (g *Genesis) Commit(db ethdb.Database, triedb *triedb.Database) (*types.Block, error) {
	config := g.Config
	if config == nil {
		config = params.AllEthashProtocolChanges
	}

	if err := config.CheckConfigForkOrder(); err != nil {
		return nil, err
	}

	// Tendermint with the Autonity Contract is prepared by toBlock.
	if g.Config != nil && (g.Config.Istanbul != nil || g.Config.SportDAO != nil || (g.Config.Tendermint != nil && !g.usesTendermintAutonity())) {
		log.Warn("Genesis, core/genesis.go, Commit(), Will SetBFT ")
		err := g.SetBFT()
		if err != nil {
			log.Error("Genesis, core/genesis.go, Commit(), Could not SetBFT ", "err", err)
			return nil, err
		}
	} else {
		msg := "Genesis, Wont set Istanbul Tendermint SportDAO Commit, is this correct ? "
		log.Warn(msg, "g.Config", g.Config)
		//panic(msg)
	}

	block, err := g.toBlock(db, triedb)
	if err != nil {
		return nil, err
	}
	if block.Number().Sign() != 0 {
		return nil, fmt.Errorf("can't commit genesis block with number > 0")
	}
	if config.Clique != nil && len(block.Extra()) < 32+crypto.SignatureLength {
		return nil, errors.New("can't start clique chain without signers")
	}
	if err := writeAlloc(&g.Alloc, db, block.Hash()); err != nil {
		return nil, err
	}
	rawdb.WriteTd(db, block.Hash(), block.NumberU64(), block.Difficulty())
	rawdb.WriteBlock(db, block)
	rawdb.WriteReceipts(db, block.Hash(), block.NumberU64(), nil)
	rawdb.WriteCanonicalHash(db, block.Hash(), block.NumberU64())
	rawdb.WriteHeadBlockHash(db, block.Hash())
	rawdb.WriteHeadFastBlockHash(db, block.Hash())
	rawdb.WriteHeadHeaderHash(db, block.Hash())
	if g.usesTendermintAutonity() {
		rawdb.WriteEpochHeaderHash(db, block.Hash())
		rawdb.WriteContractsConfig(db, block.NumberU64(), &types.ContractsConfig{
			EpochPeriod:         new(big.Int).SetUint64(g.Config.AutonityContractConfig.EpochPeriod),
			BlockPeriod:         new(big.Int).SetUint64(g.Config.AutonityContractConfig.BlockPeriod),
			GasLimit:            new(big.Int).SetUint64(g.Config.AutonityContractConfig.GasLimit),
			ClusteringThreshold: new(big.Int).SetUint64(g.Config.AutonityContractConfig.ClusteringThreshold),
			Accountability: types.AccountabilityParams{
				Range:       new(big.Int).SetUint64(g.Config.AccountabilityConfig.Range),
				Delta:       new(big.Int).SetUint64(g.Config.AccountabilityConfig.Delta),
				GracePeriod: new(big.Int),
			},
			Eip1559: types.Eip1559Params{
				MinBaseFee:               new(big.Int).SetUint64(g.Config.AutonityContractConfig.MinBaseFee),
				BaseFeeChangeDenominator: new(big.Int).SetUint64(g.Config.AutonityContractConfig.BaseFeeChangeDenominator),
				ElasticityMultiplier:     new(big.Int).SetUint64(g.Config.AutonityContractConfig.ElasticityMultiplier),
				GasLimitBoundDivisor:     new(big.Int).SetUint64(g.Config.AutonityContractConfig.GasLimitBoundDivisor),
			},
		})
	}

	if g.usesZBFT() {
		rawdb.WriteEpochHeaderHash(db, block.Hash())
		rawdb.WriteContractsConfig(db, block.NumberU64(), ZBFTContractsConfig(g.Config.ZBFT, block.GasLimit()))
	}

	if config.AutonityContractConfig != nil {
		log.Warn("Genesis, AutonityContractConfig is defined, will get AutonityContractConfig.Users and WriteEnodeWhitelist")
		enodes := make([]string, 0, len(config.AutonityContractConfig.Users)+len(config.AutonityContractConfig.GetValidators()))
		for _, v := range config.AutonityContractConfig.Users {
			if v.Enode != "" {
				enodes = append(enodes, v.Enode)
			}
		}

		// The validators of the delegated proof of stake contract (Autonity 0.10.1) are permitted too:
		// without them the whitelist of block 1 is empty, which drops every peer of a new chain.
		for _, v := range config.AutonityContractConfig.GetValidators() {
			if v.Enode != "" {
				enodes = append(enodes, v.Enode)
			}
		}

		rawdb.WriteEnodeWhitelist(db, types.NewNodes(enodes, true))
		log.Warn("Genesis, AutonityContractConfig is defined, WriteEnodeWhitelist, ", "len(enodes)", len(enodes), "enodes", enodes)
	}
	rawdb.WriteChainConfig(db, block.Hash(), config)
	return block, nil
}

// SetBFT sets default BFT(IBFT or Tendermint or SportDAO) config values
func (g *Genesis) SetBFT() error {
	if (g.Config.Sport != nil || g.Config.Istanbul != nil || g.Config.SportDAO != nil) && g.Config.AutonityContractConfig != nil {

		log.Debug("Genesis, going to SetBFT sets default BFT(IBFT or Tendermint or SportDAO) config values")

		// Only the users of type validator are validators: the contract makes the others (stake holders and participants) no
		// member of its committee, and they run no validator, so a chain which waited for their votes would never seal a block
		// (#304). The order is the one of the users.
		var validators []string
		for _, v := range g.Config.AutonityContractConfig.GetValidatorUsers() {
			if v.Address == nil {
				return errors.New("a user of type validator has no address: the autonity contract config is not prepared")
			}
			validators = append(validators, v.Address.String())
		}
		if len(validators) == 0 && len(g.Config.AutonityContractConfig.Users) > 0 {
			return errors.New("the users of the autonity contract have no user of type validator: a BFT chain needs at least one validator")
		}

		if len(validators) != 0 {
			extraData, err := g.bftValidatorExtraData(validators)
			if err != nil {
				return fmt.Errorf("can't commit genesis block with incorrect validators: %s", err)
			}
			g.SetExtraData(extraData)
		}

		log.Info("Genesis, starting BFT consensus", "committee", validators)

	} else if g.Config.Tendermint != nil && g.Config.AutonityContractConfig != nil {
		// The committee of the genesis block is selected by the contract (Autonity 1.1.1: it is in the epoch of the
		// header of the genesis block).
		if len(g.Config.AutonityContractConfig.GetValidators()) == 0 {
			return fmt.Errorf("autonity Network requires at least 1 validator")
		}
		g.Mixhash = types.TendermintDigest

		log.Info("Genesis, starting Tendermint consensus", "validators", len(g.Config.AutonityContractConfig.GetValidators()))
	} else if g.Config.ZBFT != nil {
		g.Mixhash = types.ZBFTDigest

		log.Info("Genesis, starting ZBFT consensus", "committee", len(g.Config.ZBFT.Stakers))
	} else {
		log.Warn("Genesis, core/genesis.go, SetBFT(), consensus invalid for call or AutonityContractConfig is nil, is this right ? ", "g.Config", g.Config)
	}

	log.Info("Genesis, starting BFT consensus", "extraData", common.Bytes2Hex(g.GetExtraData()), "Mixhash", g.Mixhash.Hex())

	// we have to use '1' to have TD == BlockNumber for xBFT consensus
	g.mu.Lock()
	g.Difficulty = big.NewInt(1)
	g.mu.Unlock()

	return nil
}

// MustCommit writes the genesis block and state to db, panicking on error.
// The block is committed as the canonical head block.
func (g *Genesis) MustCommit(db ethdb.Database, triedb *triedb.Database) *types.Block {
	block, err := g.Commit(db, triedb)
	if err != nil {
		panic(err)
	}
	return block
}

// bftValidatorExtraData updates Genesis ExtraData field with a new list of validators
func (g *Genesis) bftValidatorExtraData(addressList []string) ([]byte, error) {
	var validators []common.Address
	for _, address := range addressList {
		validators = append(validators, common.HexToAddress(address))
	}

	return types.PrepareExtra(g.GetExtraData(), validators)
}

func (g *Genesis) GetExtraData() []byte {
	g.mu.RLock()
	defer g.mu.RUnlock()

	return append([]byte{}, g.ExtraData...)
}

func (g *Genesis) SetExtraData(extraData []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.ExtraData = extraData
}

// GenesisBlockForTesting creates and writes a block in which addr has the given wei balance.
func GenesisBlockForTesting(db ethdb.Database, addr common.Address, balance *big.Int) *types.Block {
	g := Genesis{
		Alloc: GenesisAlloc{addr: {Balance: balance}},
	}
	triedb := triedb.NewDatabase(db, nil)
	defer triedb.Close()
	return g.MustCommit(db, triedb)
}

// DefaultGenesisBlock returns the Ethereum main net genesis block.
func DefaultGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.MainnetChainConfig,
		Nonce:      66,
		ExtraData:  hexutil.MustDecode("0x11bbe8db4e347b4e8c937c1c8370e4b5ed33adb3db69cbdb7a38e1e50b1b82fa"),
		GasLimit:   5000,
		Difficulty: big.NewInt(17179869184),
		Alloc:      decodePrealloc(mainnetAllocData),
	}
}

// DefaultTestnetGenesisBlock returns the Smilo Test network genesis block.
func DefaultTestnetGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.TestnetChainConfig,
		ExtraData:  hexutil.MustDecode("0x0000000000000000000000000000000000000000000000000000000000000000f8d9f89394ecf7e57d01d3d155e5fc33dbc7a58355685ba39c94c0ce2fd65f71c6ce82d22db11fcf7ca43357f172947cb791430d2461268691bfba6e35d8a8c7ea2e6394d54924701cd0d94d677d0a66dee75c978e175c74942f65a895741143953aabed3680177594818a5f9a94497c8fe926bc88b61e736afe7aae2ea21414671f940fbc07ebdce2bfead66f1686d67f9ea5c759e433b8410000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000c0"),
		GasLimit:   105000000,
		Difficulty: big.NewInt(1),
		Mixhash:    common.HexToHash("0x636861696e20706c6174666f726d2077697468206120636f6e736369656e6365"),
		Nonce:      0x0,
		Timestamp:  0x00,
		Alloc:      make(GenesisAlloc),
	}
}

// DefaultRinkebyGenesisBlock returns the Rinkeby network genesis block.
func DefaultRinkebyGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.RinkebyChainConfig,
		Timestamp:  1492009146,
		ExtraData:  hexutil.MustDecode("0x52657370656374206d7920617574686f7269746168207e452e436172746d616e42eb768f2244c8811c63729a21a3569731535f067ffc57839b00206d1ad20c69a1981b489f772031b279182d99e65703f0076e4812653aab85fca0f00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"),
		GasLimit:   4700000,
		Difficulty: big.NewInt(1),
		Alloc:      decodePrealloc(rinkebyAllocData),
	}
}

// DefaultGoerliGenesisBlock returns the Görli network genesis block.
func DefaultGoerliGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.GoerliChainConfig,
		Timestamp:  1548854791,
		ExtraData:  hexutil.MustDecode("0x22466c6578692069732061207468696e6722202d204166726900000000000000e0a2bd4258d2768837baa26a28fe71dc079f84c70000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"),
		GasLimit:   10485760,
		Difficulty: big.NewInt(1),
		Alloc:      decodePrealloc(rinkebyAllocData),
	}
}

// DefaultClassicGenesisBlock returns the genesis block of Ethereum Classic: the one of Ethereum, with the config of ETC.
func DefaultClassicGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.NewClassicChainConfig(),
		Nonce:      66,
		ExtraData:  hexutil.MustDecode("0x11bbe8db4e347b4e8c937c1c8370e4b5ed33adb3db69cbdb7a38e1e50b1b82fa"),
		GasLimit:   5000,
		Difficulty: big.NewInt(17179869184),
		Alloc:      decodePrealloc(mainnetAllocData),
	}
}

// DefaultMordorGenesisBlock returns the genesis block of Mordor, the test network of Ethereum Classic.
func DefaultMordorGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.NewMordorChainConfig(),
		Nonce:      0,
		Timestamp:  0x5d9676db,
		ExtraData:  hexutil.MustDecode("0x70686f656e697820636869636b656e206162737572642062616e616e61"),
		GasLimit:   0x2fefd8,
		Difficulty: big.NewInt(0x20000),
		Alloc:      GenesisAlloc{},
	}
}

// DefaultSportGenesisBlock returns the Sport network genesis block.
func DefaultSportGenesisBlock() *Genesis {
	return &Genesis{
		Config:     params.SportChainConfig,
		ExtraData:  hexutil.MustDecode("0x0000000000000000000000000000000000000000000000000000000000000000f90158f9011194980173b8cc0b4ff3c8980a4a44482bb973089ca7948e781a6488a760713473dcb8b4f46a396880b1d59450ecb9d8b2745f23f22e36f32b1d42364fbbe9d5945bde67823e9ffe688883a39e6251905188e84da694c299bd02bb7a10d0b18ceb4f85374804470bd0d8943909a47566167525c700065d705b44ba7249fb3e9419ae0b957c3da319b98f934969ba475eb4040de0945d6991946fbee6259cecd08dcfc876f67f324d379473c1a15e583eec875354f4bcce340cd33d5ab3599461b05557cf08d6cdcd070dd1898817507df7e01b949322a129578e882b1133b39af09487df937760349433da24c6296bb3219080c561447be8a9e8eb5f43949a2cdf640c91136fcac892eae5a149d5728293c7b8410000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000c0"),
		GasLimit:   210000000,
		Difficulty: big.NewInt(1),
		Mixhash:    common.HexToHash("0x636861696e20706c6174666f726d2077697468206120636f6e736369656e6365"),
		Nonce:      0x0,
		Timestamp:  0x00,
		Alloc:      make(GenesisAlloc),
	}
}

// DeveloperGenesisBlock returns the 'geth --dev' genesis block.
func DeveloperGenesisBlock(period uint64, gasLimit uint64, faucet common.Address) *Genesis {
	// Override the default period to the user requested one
	config := *params.AllCliqueProtocolChanges
	config.Clique = &params.CliqueConfig{
		Period: period,
		Epoch:  config.Clique.Epoch,
	}

	// Assemble and return the genesis with the precompiles and faucet pre-funded
	return &Genesis{
		Config:     &config,
		ExtraData:  append(append(make([]byte, 32), faucet[:]...), make([]byte, crypto.SignatureLength)...),
		GasLimit:   gasLimit,
		Difficulty: big.NewInt(1),
		Alloc: map[common.Address]types.Account{
			common.BytesToAddress([]byte{1}): {Balance: big.NewInt(1)}, // ECRecover
			common.BytesToAddress([]byte{2}): {Balance: big.NewInt(1)}, // SHA256
			common.BytesToAddress([]byte{3}): {Balance: big.NewInt(1)}, // RIPEMD
			common.BytesToAddress([]byte{4}): {Balance: big.NewInt(1)}, // Identity
			common.BytesToAddress([]byte{5}): {Balance: big.NewInt(1)}, // ModExp
			common.BytesToAddress([]byte{6}): {Balance: big.NewInt(1)}, // ECAdd
			common.BytesToAddress([]byte{7}): {Balance: big.NewInt(1)}, // ECScalarMul
			common.BytesToAddress([]byte{8}): {Balance: big.NewInt(1)}, // ECPairing
			common.BytesToAddress([]byte{9}): {Balance: big.NewInt(1)}, // BLAKE2b
			faucet:                           {Balance: new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(9))},
		},
	}
}

func decodePrealloc(data string) GenesisAlloc {
	var p []struct{ Addr, Balance *big.Int }
	if err := rlp.NewStream(strings.NewReader(data), 0).Decode(&p); err != nil {
		panic(err)
	}
	ga := make(types.GenesisAlloc, len(p))
	for _, account := range p {
		ga[common.BigToAddress(account.Addr)] = GenesisAccount{Balance: account.Balance}
	}
	return ga
}
