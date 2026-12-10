package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"maps"
	"math/big"
	"net"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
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
	absenteesComputerAddress = common.BytesToAddress([]byte{248})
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

// precompile returns the precompiled contract at addr under the active rules. An EVM whose
// precompiled contracts were set (SetPrecompiles, eth_simulateV1) only has those.
func (evm *EVM) precompile(addr common.Address) (PrecompiledContract, bool) {
	if evm.precompiles != nil {
		p, ok := evm.precompiles[addr]
		return p, ok
	}
	if p, ok := activePrecompiledContracts(evm.chainRules)[addr]; ok {
		return p, true
	}
	// Only Tendermint chains run the Autonity Contract version that needs this.
	// Enabling it elsewhere would change the state transition of existing chains.
	if evm.chainConfig.Tendermint != nil {
		if p, ok := tendermintOnlyPrecompile(addr); ok {
			return p, true
		}
	}
	return nil, false
}

// tendermintOnlyPrecompile is the precompiled contract the Tendermint chains have at the address, and the
// other chains do not.
func tendermintOnlyPrecompile(addr common.Address) (PrecompiledContract, bool) {
	switch addr {
	case checkEnodeAddress:
		return &checkEnode{}, true
	case absenteesComputerAddress:
		return &absenteesComputer{}, true
	case upgraderAddress:
		return &Upgrader{}, true
	case committeeSelectorAddress:
		return &CommitteeSelector{}, true
	case popVerifierAddress:
		return &POPVerifier{}, true
	}
	return TendermintPrecompile(addr)
}

// SetPrecompiles sets the precompiled contracts of the EVM, in place of the ones of its rules. It is only
// used through RPC calls (eth_simulateV1), and it is not thread-safe.
func (evm *EVM) SetPrecompiles(precompiles PrecompiledContracts) {
	evm.precompiles = precompiles
}

// ActivePrecompiledContracts returns a copy of the precompiled contracts the EVM has now: the ones of its
// rules, and the ones of a Tendermint chain.
func (evm *EVM) ActivePrecompiledContracts() PrecompiledContracts {
	if evm.precompiles != nil {
		return maps.Clone(evm.precompiles)
	}
	res := ActivePrecompiledContracts(evm.chainRules)
	if evm.chainConfig.Tendermint != nil {
		for _, addr := range []common.Address{checkEnodeAddress, absenteesComputerAddress, upgraderAddress, committeeSelectorAddress, popVerifierAddress} {
			p, _ := tendermintOnlyPrecompile(addr)
			res[addr] = p
		}
		PrecompiledContractRWMutex.RLock()
		for addr, p := range tendermintPrecompiles {
			res[addr] = p
		}
		PrecompiledContractRWMutex.RUnlock()
	}
	return res
}

// ---- the protocol only precompiled contracts of Autonity 0.13.0 ----

const (
	// offset constants of Validator struct from Autonity.sol
	BondedStakeOffset  = 5
	ConsensusKeyOffset = 17
	StateOffset        = 18
	// Constant Threshold used in CommitteeSelector
	StakeThreshold = 0
	ActiveState    = 0
	// DataLen is the number of bytes each solidity variable occupies in memory if not compacted
	DataLen = common.HashLength
)

var (
	errUnauthorized       = errors.New("caller address not authorized")
	errBadUpgradeTarget   = errors.New("target address not authorized")
	errBadInput           = errors.New("input is invalid")
	errBadCommitteeSize   = errors.New("invalid max committee size")
	errBadValidatorSize   = errors.New("invalid size of validator list")
	errNoActiveValidator  = errors.New("no active validators with positive stake")
	errBadConsensusKeyLen = errors.New("invalid consensus key length")
	errExcludedValidator  = errors.New("excluding validator")
	errNonEmptyProof      = errors.New("activity proof should be empty")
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
	code := input[common.AddressLength:]
	// only the protocol contracts can be upgraded (Autonity 1.1.1)
	allowed := false
	for _, protocolContract := range params.ProtocolContracts {
		if protocolContract == targetContract {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errBadUpgradeTarget
	}
	// input is TARGET_ADDRESS + DEPLOY_CALLDATA
	_, _, _, err := evm.Replace(params.DeployerAddress, code, targetContract)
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
	validators := make([]types.CommitteeMember, 0, validatorListSize)
	mapKey := make([]byte, DataLen*2)
	copy(mapKey[DataLen:], inputs.validatorsSlot)
	for i := 0; i < validatorListSize; i++ {
		if user, err := a.getValidatorInfo(mapKey, addressOffset.Bytes(), stakeThreshold, activeState, caller, stateDB); err == nil {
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
	types.SortCommitteeMembers(validators)

	err := a.updateCommittee(inputs, validators, committeeSize, caller, stateDB)
	return nil, err
}

func (a *CommitteeSelector) updateCommittee(
	inputs *CommitteeInput, validators []types.CommitteeMember, committeeSize int, caller common.Address, stateDB StateDB,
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
		stateDB.SetState(caller, common.BigToHash(committeeOffset), common.BytesToHash(validators[i].Address[:]))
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
) (types.CommitteeMember, error) {

	nodeAddress := common.BytesToAddress(stateDB.GetState(caller, common.BytesToHash(addressSlot)).Bytes())
	// We need reference of validator mapping + relative offset of bondedStake + relative offset of state
	copy(mapKey[DataLen-common.AddressLength:DataLen], nodeAddress.Bytes())
	mapItemSlot := crypto.Keccak256Hash(mapKey).Big()
	stakeSlot := new(big.Int).Add(mapItemSlot, big.NewInt(BondedStakeOffset)).Bytes()
	bondedStake := stateDB.GetState(caller, common.BytesToHash(stakeSlot)).Big()
	stateSlot := new(big.Int).Add(mapItemSlot, big.NewInt(StateOffset)).Bytes()
	state := stateDB.GetState(caller, common.BytesToHash(stateSlot)).Big()
	// take validator if the stake is greater than threshold, for now threshold = 0
	if bondedStake.Cmp(stakeThreshold) == 1 && state.Cmp(expectedState) == 0 {
		return types.CommitteeMember{
			Address:     nodeAddress,
			VotingPower: bondedStake,
		}, nil
	}
	return types.CommitteeMember{}, errExcludedValidator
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

// ---- the activity proof of Autonity 1.1.1: the absentees of a block, for the omission accountability ----

// readCommittee reads the committee from the storage of the Autonity contract. A state which gives garbage (a state
// which is being closed gives zeros, issue 184) is an error of the call, never a panic of the node.
func readCommittee(db StateDB, caller common.Address, committeeSlot common.Hash) (*types.Committee, error) {
	committeeSize := int(db.GetState(caller, committeeSlot).Big().Uint64())
	members := make([]types.CommitteeMember, committeeSize)

	committeeOffset := crypto.Keccak256Hash(committeeSlot.Bytes())
	for i := 0; i < committeeSize; i++ {
		nodeAddress := common.BytesToAddress(db.GetState(caller, committeeOffset).Bytes())
		committeeOffset = common.BytesToHash(new(big.Int).Add(committeeOffset.Big(), common.Big1).Bytes())
		votingPower := db.GetState(caller, committeeOffset).Big()
		committeeOffset = common.BytesToHash(new(big.Int).Add(committeeOffset.Big(), common.Big1).Bytes())
		// the reading of the consensus key assumes that the key is 48 bytes long. This will break if the consensus key changes length.
		consensusKeySlot := crypto.Keccak256Hash(committeeOffset.Bytes())
		consensusKeyBytes1 := db.GetState(caller, consensusKeySlot).Bytes()
		consensusKeySlot = common.BytesToHash(new(big.Int).Add(consensusKeySlot.Big(), common.Big1).Bytes())
		consensusKeyBytes2 := db.GetState(caller, consensusKeySlot).Bytes()
		consensusKeyBytes := append(consensusKeyBytes1, consensusKeyBytes2[:blst.BLSPubkeyLength-DataLen]...)
		committeeOffset = common.BytesToHash(new(big.Int).Add(committeeOffset.Big(), common.Big1).Bytes())

		members[i] = types.CommitteeMember{
			Address:           nodeAddress,
			VotingPower:       votingPower,
			ConsensusKeyBytes: consensusKeyBytes,
		}
	}

	committee := &types.Committee{Members: members}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("cannot unmarshal bls public keys from committee members: %w", err)
	}
	return committee, nil
}

type absenteesComputer struct{}

func (c absenteesComputer) RequiredGas(_ []byte) uint64 {
	return params.AbsenteesComputerGas
}

func (c absenteesComputer) Run(input []byte, blockNumber uint64, evm *EVM, caller common.Address) ([]byte, error) {
	// if we are in testMode (used by truffle tests) just return no absents and zero effort
	if evm.chainConfig.TestMode {
		return makeReturnData(false, common.Big0, []common.Address{}), nil
	}

	if caller != params.OmissionAccountabilityContractAddress {
		return nil, errUnauthorized
	}

	// input is always one packed boolean (1 byte) + 2 uint256 (32 bytes each)
	if len(input) != 1+DataLen+DataLen {
		// TODO(lorenzo): should we panic here? incorrect input --> we have a programming error. However other precompiles deal with it this way
		return nil, errBadInput
	}
	if !(input[0] == byte(0) || input[0] == byte(1)) {
		return nil, errBadInput
	}
	mustBeEmpty := input[0] == byte(1)
	delta := new(big.Int).SetBytes(input[1:33])
	committeeSlot := common.BytesToHash(input[33:])

	proof := evm.Context.ActivityProof
	targetRound := evm.Context.ActivityProofRound

	// during the first delta blocks of the epoch, the proof should be empty. If not, reject proposal
	if mustBeEmpty {
		if proof != nil {
			return nil, errNonEmptyProof
		}
		return makeReturnData(false, new(big.Int), []common.Address{}), nil
	}

	// at this point the proof should not be empty and should contain at least quorum voting power, otherwise the proposer is faulty
	if proof == nil {
		return makeReturnData(true, new(big.Int), []common.Address{}), nil
	}

	targetHeight := blockNumber - delta.Uint64()
	targetHash := evm.Context.GetHash(targetHeight)
	headerSeal := message.PrepareCommittedSeal(targetHash, int64(targetRound), new(big.Int).SetUint64(targetHeight))

	committee, err := readCommittee(evm.StateDB, caller, committeeSlot)
	if err != nil {
		return nil, err
	}
	signers, power, err := proof.Validate(headerSeal, committee, true)
	if err != nil {
		// it should never happen that we cannot aggregate public keys fetched from state
		if errors.Is(err, types.ErrNonAggregatablePublicKeys) {
			return nil, fmt.Errorf("cannot aggregate keys fetched from state: %w", err)
		}
		return nil, fmt.Errorf("invalid activity proof: %w", err)
	}

	proposerEffort := new(big.Int).Set(power)
	proposerEffort.Sub(proposerEffort, bft.Quorum(committee.TotalVotingPower()))

	absentees := deriveAbsentees(signers, committee)
	return makeReturnData(false, proposerEffort, absentees), nil
}

func makeReturnData(isProposerFaulty bool, proposerEffort *big.Int, absentees []common.Address) []byte {
	// do not pack the bool to make decoding easier in precompiled.sol
	length := DataLen + DataLen + DataLen + DataLen // 1 bool + 1 uint256 + the offset of the dynamic addresses array + the length of the dynamic addresses array

	out := make([]byte, length)
	if isProposerFaulty {
		copy(out[0:DataLen], common.LeftPadBytes([]byte{1}, DataLen))
	} else {
		copy(out[0:DataLen], common.LeftPadBytes([]byte{0}, DataLen))
	}
	copy(out[DataLen:DataLen*2], common.LeftPadBytes(proposerEffort.Bytes(), DataLen))

	copy(out[DataLen*2:DataLen*3], common.LeftPadBytes(new(big.Int).SetUint64(DataLen*3).Bytes(), DataLen))              // offset
	copy(out[DataLen*3:DataLen*4], common.LeftPadBytes(new(big.Int).SetUint64(uint64(len(absentees))).Bytes(), DataLen)) // length

	for _, absentee := range absentees {
		out = append(out, common.LeftPadBytes(absentee.Bytes(), DataLen)...)
	}

	return out
}

func deriveAbsentees(signers map[common.Address]struct{}, committee *types.Committee) []common.Address {
	var absentees []common.Address
	for _, member := range committee.Members {
		_, found := signers[member.Address]
		if !found {
			absentees = append(absentees, member.Address)
		}
	}
	return absentees
}

// POPVerifier verifies the proof of possession of consensus key.
