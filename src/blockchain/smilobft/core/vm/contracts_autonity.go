package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// checkEnodeAddress is where the Autonity Contract expects the enode check, see
// contracts/autonity_tendermint_0130/contract/contracts/Precompiled.sol.
var checkEnodeAddress = common.BytesToAddress([]byte{255})

// The protocol only precompiled contracts of Autonity 0.13.0 (see Precompiled.sol): the upgrade of a contract,
// the selection of the committee, and the verifier of the proof of possession of a consensus key.
var (
	upgraderAddress          = common.BytesToAddress([]byte{249})
	committeeSelectorAddress = common.BytesToAddress([]byte{250})
	popVerifierAddress       = common.BytesToAddress([]byte{251})
)

// autonityContractAddress is where the protocol deploys the Autonity Contract
// from the zero address, see contracts/autonity_tendermint_0130.
var autonityContractAddress = crypto.CreateAddress(common.Address{}, 0)

// maxCodeSize returns the size limit for a contract created by caller at address.
// Only the protocol deploys (and upgrades) the Autonity Contract: no transaction
// can have the zero address as its sender, so users can't use the higher limit.
func (evm *EVM) maxCodeSize(caller, address common.Address) int {
	if evm.chainConfig.Tendermint != nil && caller == (common.Address{}) && address == autonityContractAddress {
		return params.MaxAutonityCodeSize
	}
	return evm.chainConfig.GetMaxCodeSize(evm.Context.BlockNumber)
}

// maxEnodeInput bounds the work done for a caller. The Autonity Contract passes
// about 200 bytes, and the gas cost doesn't depend on the size of the input.
const maxEnodeInput = 1024

var (
	errEmptyEnode    = errors.New("invalid enode - empty")
	errOversizeEnode = errors.New("invalid enode - input too long")
)

// checkEnode implemented as a native contract. It only validates the syntax of
// the enode URL: the result has to be the same on every node, so host names are
// never resolved through DNS here.
//
// The Autonity Contract of 0.10.1 passes the enode string as it is and reads two words: the address
// of the node (left aligned: the contract shifts it by 96 bits), and 0 if the enode is well formed, 1
// if it is not (the contract reverts with "enode error"). The contract of 0.7.x read a bool.
type checkEnode struct{}

func (c *checkEnode) RequiredGas(_ []byte) uint64 {
	return params.AutonityEnodeCheckGas
}

func (c *checkEnode) Run(input []byte, _ uint64, _ *EVM, _ common.Address) ([]byte, error) {
	// Any account can call a precompile, so bad input must never panic.
	if len(input) == 0 {
		return nil, errEmptyEnode
	}
	if len(input) > maxEnodeInput {
		return nil, errOversizeEnode
	}
	out := make([]byte, 64)

	noResolve := func(string) ([]net.IP, error) {
		return []net.IP{{127, 0, 0, 1}}, nil
	}
	node, err := enode.ParseV4CustomResolve(string(input), noResolve)
	if err != nil {
		copy(out[32:], true32Byte)
		return out, nil
	}
	copy(out, crypto.PubkeyToAddress(*node.Pubkey()).Bytes())
	copy(out[32:], false32Byte)
	return out, nil
}

// tendermintPrecompiles are the precompiled contracts of the Tendermint chains which are not part of
// Ethereum: the verifiers of the proofs of the fault detector (Autonity 0.12.0), called by the
// Accountability contract. They are registered when the node starts and read by every EVM of a Tendermint
// chain. Other chains do not have them: the same address is an empty account there.
var tendermintPrecompiles = map[common.Address]PrecompiledContract{}

// RegisterTendermintPrecompiles adds precompiled contracts to the Tendermint chains. It replaces the contract
// of an address which is registered already (a node which starts its chain again in the same process).
func RegisterTendermintPrecompiles(contracts map[common.Address]PrecompiledContract) {
	PrecompiledContractRWMutex.Lock()
	defer PrecompiledContractRWMutex.Unlock()
	for address, contract := range contracts {
		tendermintPrecompiles[address] = contract
	}
}

// TendermintPrecompile gives the precompiled contract which the Tendermint chains have at the address.
func TendermintPrecompile(address common.Address) (PrecompiledContract, bool) {
	PrecompiledContractRWMutex.RLock()
	defer PrecompiledContractRWMutex.RUnlock()
	p, ok := tendermintPrecompiles[address]
	return p, ok
}

// precompile returns the precompiled contract at addr under the active rules.
func (evm *EVM) precompile(addr common.Address) (PrecompiledContract, bool) {
	var precompiles map[common.Address]PrecompiledContract
	switch {
	case evm.chainRules.IsBerlin:
		precompiles = PrecompiledContractsBerlin
	case evm.chainRules.IsIstanbul:
		precompiles = PrecompiledContractsIstanbul
	case evm.chainRules.IsByzantium:
		precompiles = PrecompiledContractsByzantium
	default:
		precompiles = PrecompiledContractsHomestead
	}
	if p, ok := precompiles[addr]; ok {
		return p, true
	}
	// Only Tendermint chains run the Autonity Contract version that needs this.
	// Enabling it elsewhere would change the state transition of existing chains.
	if evm.chainConfig.Tendermint != nil {
		switch addr {
		case checkEnodeAddress:
			return &checkEnode{}, true
		case upgraderAddress:
			return &Upgrader{}, true
		case committeeSelectorAddress:
			return &CommitteeSelector{}, true
		case popVerifierAddress:
			return &POPVerifier{}, true
		}
		PrecompiledContractRWMutex.RLock()
		defer PrecompiledContractRWMutex.RUnlock()
		if p, ok := tendermintPrecompiles[addr]; ok {
			return p, true
		}
	}
	return nil, false
}

// ---- the protocol only precompiled contracts of Autonity 0.13.0 ----

const (
	// offset constants of Validator struct from Autonity.sol
	OracleOffset       = 2
	BondedStakeOffset  = 5
	ConsensusKeyOffset = 18
	StateOffset        = 19
	// Constant Threshold used in CommitteeSelector
	StakeThreshold = 0
	ActiveState    = 0
	// DataLen is the number of bytes each solidity variable occupies in memory if not compacted
	DataLen = common.HashLength
)

// error variables for committee selector
var (
	errUnauthorized       = errors.New("caller address not authorize")
	errBadInput           = errors.New("not enough input")
	errBadCommitteeSize   = errors.New("invalid max committee size")
	errBadValidatorSize   = errors.New("invalid size of validator list")
	errNoActiveValidator  = errors.New("no active validators with positive stake")
	errBadConsensusKeyLen = errors.New("invalid consensus key length")
)

type Upgrader struct{}

func (u *Upgrader) RequiredGas(_ []byte) uint64 {
	return params.ProtocolOnlyBaseGas
}

func (u *Upgrader) Run(input []byte, _ uint64, evm *EVM, caller common.Address) ([]byte, error) {
	if caller != params.UpgradeManagerContractAddress {
		return nil, errUnauthorized
	}
	if len(input) < common.AddressLength+1 {
		return nil, errBadInput
	}
	targetContract := common.BytesToAddress(input[:common.AddressLength])
	// input is TARGET_ADDRESS + DEPLOY_CALLDATA
	_, _, _, err := evm.Replace(AccountRef(params.DeployerAddress), input[common.AddressLength:], targetContract)
	return nil, err
}

type CommitteeSelector struct{}

type CommitteeInput struct {
	validatorListSlot         []byte
	validatorsSlot            []byte
	committeeSlot             []byte
	epochTotalBondedStakeSlot []byte
	maxCommitteeSize          uint64
}

func (a *CommitteeSelector) RequiredGas(input []byte) uint64 {
	return params.ProtocolOnlyBaseGas
}

func (a *CommitteeSelector) Run(input []byte, _ uint64, evm *EVM, caller common.Address) ([]byte, error) {
	// skip auth check if run in test mode
	if !evm.chainConfig.TestMode && caller != params.AutonityContractAddress {
		return nil, errUnauthorized
	}
	// input
	if len(input) < 5*DataLen {
		return nil, errBadInput
	}
	inputs := &CommitteeInput{}
	offset := 0
	inputs.validatorListSlot = input[offset : offset+DataLen]
	offset += DataLen
	inputs.validatorsSlot = input[offset : offset+DataLen]
	offset += DataLen
	inputs.committeeSlot = input[offset : offset+DataLen]
	offset += DataLen
	inputs.epochTotalBondedStakeSlot = input[offset : offset+DataLen]
	offset += DataLen
	maxCommitteeSize := big.NewInt(0).SetBytes(input[offset : offset+DataLen])
	if !maxCommitteeSize.IsUint64() {
		return nil, errBadCommitteeSize
	}
	inputs.maxCommitteeSize = maxCommitteeSize.Uint64()

	stateDB := evm.StateDB
	// detailed specifications on how to read state variable from slot: https://docs.soliditylang.org/en/latest/internals/layout_in_storage.html#storage-inplace-encoding
	// validatorListSlot has the size of the array validatorList
	validatorListSizeBig := stateDB.GetState(caller, common.BytesToHash(inputs.validatorListSlot)).Big()
	if !validatorListSizeBig.IsUint64() {
		return nil, errBadValidatorSize
	}
	validatorListSize := int(validatorListSizeBig.Uint64())
	addressOffset := crypto.Keccak256Hash(inputs.validatorListSlot).Big()
	stakeThreshold := big.NewInt(StakeThreshold)
	activeState := big.NewInt(ActiveState)

	// get validators from DB
	// scope to improve: read validators from DB concurrently
	// NOTE: (if read concurrently) the order of the validators in the array after reading is done should not be depenedent on concurrent thread completion (ideally)
	validators := make([]*types.CommitteeMember, 0, validatorListSize)
	mapKey := make([]byte, DataLen*2)
	copy(mapKey[DataLen:], inputs.validatorsSlot)
	for i := 0; i < validatorListSize; i++ {
		user := a.getValidatorInfo(mapKey, addressOffset.Bytes(), stakeThreshold, activeState, caller, stateDB)
		if user != nil {
			validators = append(validators, user)
		}
		// goto next slot
		addressOffset.Add(addressOffset, common.Big1)
	}

	if len(validators) == 0 {
		return nil, errNoActiveValidator
	}

	committeeSize := len(validators)
	if maxSize := int(inputs.maxCommitteeSize); maxSize < committeeSize {
		committeeSize = maxSize
	}
	// sort validators according to their voting power in descending order
	// stable sort keeps the original order of equal elements
	sort.SliceStable(validators, func(i, j int) bool {
		return validators[i].VotingPower.Cmp(validators[j].VotingPower) > 0
	})

	err := a.updateCommittee(inputs, validators, committeeSize, caller, stateDB)
	return nil, err
}

func (a *CommitteeSelector) updateCommittee(
	inputs *CommitteeInput, validators []*types.CommitteeMember, committeeSize int, caller common.Address, stateDB StateDB,
) error {
	// write committee to persistent storage
	oldCommitteeSize := int(stateDB.GetState(caller, common.BytesToHash(inputs.committeeSlot)).Big().Uint64())
	// 8 bytes for uint64
	committeeLenBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(committeeLenBytes, uint64(committeeSize))
	// save committeeSize in committeeSlot
	stateDB.SetState(caller, common.BytesToHash(inputs.committeeSlot), common.BytesToHash(committeeLenBytes))
	// put new committee members : type CommitteeMember
	committeeOffset := crypto.Keccak256Hash(inputs.committeeSlot).Big()
	totalStake := big.NewInt(0)
	mapKey := make([]byte, DataLen*2)
	copy(mapKey[DataLen:], inputs.validatorsSlot)
	for i := 0; i < committeeSize; i++ {
		// the order has to be in sync with Committee struct in Autonity.sol
		// save address
		stateDB.SetState(caller, common.BigToHash(committeeOffset), validators[i].Address.Hash())
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)
		// save voting power
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.BytesToHash(validators[i].VotingPower.Bytes()))
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)

		// read and then save consensus key (bytes)
		copy(mapKey[DataLen-common.AddressLength:DataLen], validators[i].Address.Bytes())
		mapItemSlot := crypto.Keccak256Hash(mapKey).Big()
		mapItemSlot.Add(mapItemSlot, big.NewInt(ConsensusKeyOffset))
		consensusKeyBytes := stateDB.GetState(caller, common.BigToHash(mapItemSlot)).Bytes()
		// if last bit is not set, then data is short and contains all the info
		// otherwise we have (2*length + 1) at the slot and the bytes is saved as bytes1[]
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.BytesToHash(consensusKeyBytes))
		if (consensusKeyBytes[DataLen-1] & 1) == 1 {
			keyLenBig := new(big.Int).SetBytes(consensusKeyBytes)
			if !keyLenBig.IsUint64() {
				return errBadConsensusKeyLen
			}
			keyLen := int(keyLenBig.Int64()-1) / 2
			bytesSlot := make([]byte, DataLen)
			// the offset is calculated the same way as dynamic array
			readOffset := crypto.Keccak256Hash(mapItemSlot.FillBytes(bytesSlot)).Big()
			writeOffset := crypto.Keccak256Hash(committeeOffset.FillBytes(bytesSlot)).Big()
			// bytes1 is only 1 byte long, so 32 elements are compacted in a single slot
			for j := 0; j < keyLen; j += 32 {
				keyChunk := stateDB.GetState(caller, common.BigToHash(readOffset))
				stateDB.SetState(caller, common.BigToHash(writeOffset), keyChunk)
				readOffset.Add(readOffset, common.Big1)
				writeOffset.Add(writeOffset, common.Big1)
			}
		}
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)

		totalStake = totalStake.Add(totalStake, validators[i].VotingPower)
	}
	// write epochTotalBondedStake
	stateDB.SetState(caller, common.BytesToHash(inputs.epochTotalBondedStakeSlot), common.BytesToHash(totalStake.Bytes()))

	// delete old committee members, if any
	for i := committeeSize; i < oldCommitteeSize; i++ {
		// delete address
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.Hash{})
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)
		// delete voting power
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.Hash{})
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)
		// delete consensus key
		// read its length first
		consensusKeyBytes := stateDB.GetState(caller, common.BigToHash(committeeOffset)).Bytes()
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.Hash{})
		if (consensusKeyBytes[DataLen-1] & 1) == 1 {
			// consens key is a big bytes data, stored in different slots
			keyLenBig := new(big.Int).SetBytes(consensusKeyBytes)
			if !keyLenBig.IsUint64() {
				return errBadConsensusKeyLen
			}
			keyLen := int(keyLenBig.Int64()-1) / 2
			bytesSlot := make([]byte, DataLen)
			// the offset is calculated the same way as dynamic array
			keyChunkOffset := crypto.Keccak256Hash(committeeOffset.FillBytes(bytesSlot)).Big()
			// bytes1 is only 1 byte long, so 32 elements are compacted in a single slot
			for j := 0; j < keyLen; j += 32 {
				stateDB.SetState(caller, common.BigToHash(keyChunkOffset), common.Hash{})
				keyChunkOffset.Add(keyChunkOffset, common.Big1)
			}
		}
		// goto next slot
		committeeOffset.Add(committeeOffset, common.Big1)
	}
	return nil
}

// solidity storage layout: https://docs.soliditylang.org/en/latest/internals/layout_in_storage.html#storage-inplace-encoding
func (a *CommitteeSelector) getValidatorInfo(
	mapKey []byte, addressSlot []byte, stakeThreshold *big.Int, expectedState *big.Int, caller common.Address, stateDB StateDB,
) *types.CommitteeMember {

	nodeAddress := common.BytesToAddress(stateDB.GetState(caller, common.BytesToHash(addressSlot)).Bytes())
	// We need reference of validator mapping + relative offset of bondedStake + relavtive offset of state
	copy(mapKey[DataLen-common.AddressLength:DataLen], nodeAddress.Bytes())
	mapItemSlot := crypto.Keccak256Hash(mapKey).Big()
	stakeSlot := new(big.Int).Add(mapItemSlot, big.NewInt(BondedStakeOffset)).Bytes()
	bondedStake := stateDB.GetState(caller, common.BytesToHash(stakeSlot)).Big()
	stateSlot := new(big.Int).Add(mapItemSlot, big.NewInt(StateOffset)).Bytes()
	state := stateDB.GetState(caller, common.BytesToHash(stateSlot)).Big()
	// take validator if the stake is greater than threshold, for now threshold = 0
	if bondedStake.Cmp(stakeThreshold) == 1 && state.Cmp(expectedState) == 0 {
		return &types.CommitteeMember{
			Address:     nodeAddress,
			VotingPower: bondedStake,
		}
	}
	return nil
}

// POPVerifier verifies the proof of possession of consensus key.
type POPVerifier struct{}

func (b *POPVerifier) RequiredGas(_ []byte) uint64 {
	return params.POPVerifierGas
}

func (b *POPVerifier) Run(input []byte, _ uint64, _ *EVM, _ common.Address) ([]byte, error) {
	totalBytes := ArrayLenBytes + POPBytes
	if len(input) != totalBytes {
		return failure32Byte, fmt.Errorf("invalid proof - empty")
	}

	signatureOffset := ArrayLenBytes + blst.BLSPubkeyLength
	treasuryOffset := signatureOffset + blst.BLSSignatureLength
	keyBytes := input[ArrayLenBytes:signatureOffset]
	sigBytes := input[signatureOffset:treasuryOffset]
	treasuryBytes := input[treasuryOffset:]

	key, err := blst.PublicKeyFromBytes(keyBytes)
	if err != nil {
		return failure32Byte, err
	}
	sig, err := blst.SignatureFromBytes(sigBytes)
	if err != nil {
		return failure32Byte, err
	}

	if sig.IsZero() {
		return failure32Byte, autcrypto.ErrorInvalidPOP
	}

	err = autcrypto.BLSPOPVerify(key, sig, treasuryBytes)
	if err != nil {
		return failure32Byte, err
	}
	return successResult, nil
}
