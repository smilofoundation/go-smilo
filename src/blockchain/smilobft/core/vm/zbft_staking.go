package vm

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The native staking of ZBFT chains (issue 252) is the account params.ZBFTStakingAddress: a transaction (or a call) to it with
// the coin of the seats bonds, one without value unbonds or claims. It is not a precompile of the table: a precompile does not
// see the value or the callee, and CALLCODE, DELEGATECALL and STATICCALL would run it too. Only evm.Call comes here, and a
// call to the account by the others reaches an account with no code, which does nothing.
//
// The input is an operation byte and its fields:
//
//	0x01 bond:   flag (1 byte: 1 = first bond), then if flag is 1: consensus key (48) and proof of possession (96) (the chain
//	             keeps no enode); the value of the call is the coin of the seats
//	0x02 unbond: the number of seats (8 bytes, big endian), no value
//	0x03 claim:  nothing, no value
//	0x04 term keys: the term (8 bytes), the number of keys n (1 byte), then n times: seal address (20), BLS key (48), proof of
//	             possession (96), signature of the seal key (65); no value
//	0x05 evidence of an equivocation: the RLP of staking.Equivocation (the seal address and two signed statements); no value. The
//	             staker of the key is punished, the sender earns a share (staking/evidence.go)
//	0x06 a proof of the rules of the paper (staking/faults.go): the RLP of staking.FaultReport (the ordered seal addresses of the
//	             committee of the epoch of the message and the RLP of the proof); no value. A staker only. Only on a chain with
//	             slash-rule-bps: a fault is punished like an equivocation, an accusation is punished unless the accused answers
//	             with an innocence proof in the window
const (
	StakingOpBond     = 0x01
	StakingOpUnbond   = 0x02
	StakingOpClaim    = 0x03
	StakingOpTermKeys = 0x04
	StakingOpEvidence = 0x05
	StakingOpFault    = 0x06

	stakingGasBond     = 250_000 // two pairings for the proof, the writes of the record
	stakingGasUnbond   = 80_000
	stakingGasClaim    = 60_000
	stakingGasPerEntry = 10_000
	stakingGasTermKey  = 300_000 // a pairing for the proof of possession, the recovery of the seal key, the writes of the record
	stakingGasEvidence = 450_000 // two signatures to verify (a pairing each), the writes of the penalty
)

var (
	stakingBondTopic    = crypto.Keccak256Hash([]byte("Bond(address,uint256)"))
	stakingUnbondTopic  = crypto.Keccak256Hash([]byte("Unbond(address,uint256)"))
	stakingClaimTopic   = crypto.Keccak256Hash([]byte("Claim(address,uint256)"))
	stakingSlashTopic   = crypto.Keccak256Hash([]byte("Slash(address,uint256)"))
	errStakingPrivate   = errors.New("staking: the staking account is public only")
	errStakingReadOnly  = errors.New("staking: the call is read only")
	errStakingInput     = errors.New("staking: the input is not valid")
	errStakingNoValue   = errors.New("staking: this operation takes no value")
	errStakingBalance   = errors.New("staking: the account has less coin than it owes")
	errStakingNoChanges = errors.New("staking: the chain is not a ZBFT chain")
)

// stakingParams are the parameters of the chain for the staking.
func (evm *EVM) stakingParams() (*staking.Params, error) {
	z := evm.chainConfig.ZBFT
	if z == nil {
		return nil, errStakingNoChanges
	}
	return staking.ParamsOf(evm.chainConfig.ChainID, z), nil
}

// revertWith is a failed call which keeps its leftover gas: the error is ErrExecutionReverted, the reason is the output.
func revertWith(gas uint64, reason error) ([]byte, uint64, error) {
	return []byte(reason.Error()), gas, ErrExecutionReverted
}

// runZBFTStaking is the call of the staking account. The coin of the call has been moved to the account already; an error
// reverts the call (the coin goes back with it).
func (evm *EVM) runZBFTStaking(caller common.Address, input []byte, gas uint64, value *uint256.Int) ([]byte, uint64, error) {
	// public only: the state which the call runs on must be the public state (the flag isPrivate of Call says that the account
	// exists in the private state, which for a chain with no private state is the public one)
	if any(evm.StateDB) != any(evm.publicState) || evm.smiloReadOnly || evm.readOnly {
		return revertWith(gas, errStakingPrivate)
	}
	p, err := evm.stakingParams()
	if err != nil {
		return revertWith(gas, err)
	}
	if len(input) == 0 {
		return revertWith(gas, errStakingInput)
	}
	height := evm.Context.BlockNumber.Uint64()
	db := evm.StateDB
	switch input[0] {
	case StakingOpBond:
		if gas < stakingGasBond {
			return nil, 0, ErrOutOfGas
		}
		gas -= stakingGasBond
		if value.IsZero() || len(input) < 2 {
			return revertWith(gas, errStakingInput)
		}
		var key, pop []byte
		rest := input[2:]
		switch input[1] {
		case 0:
			if len(rest) != 0 {
				return revertWith(gas, errStakingInput)
			}
		case 1:
			if len(rest) != 48+96 {
				return revertWith(gas, errStakingInput)
			}
			key, pop = rest[:48], rest[48:144]
		default:
			return revertWith(gas, errStakingInput)
		}
		if err := staking.Bond(db, p, caller, value.ToBig(), key, pop); err != nil {
			return revertWith(gas, err)
		}
		evm.stakingLog(stakingBondTopic, caller, value.ToBig())
		return nil, gas, nil
	case StakingOpUnbond:
		if gas < stakingGasUnbond {
			return nil, 0, ErrOutOfGas
		}
		gas -= stakingGasUnbond
		if !value.IsZero() {
			return revertWith(gas, errStakingNoValue)
		}
		if len(input) != 9 {
			return revertWith(gas, errStakingInput)
		}
		seats := new(big.Int).SetBytes(input[1:]).Uint64()
		if err := staking.Unbond(db, p, caller, seats, height); err != nil {
			return revertWith(gas, err)
		}
		evm.stakingLog(stakingUnbondTopic, caller, new(big.Int).SetUint64(seats))
		return nil, gas, nil
	case StakingOpTermKeys:
		if len(input) < 1+8+1 {
			return revertWith(gas, errStakingInput)
		}
		n := int(input[9])
		const entry = 20 + 48 + 96 + 65
		if n == 0 || n > staking.MaxTermKeysPerCall || len(input) != 10+n*entry {
			return revertWith(gas, errStakingInput)
		}
		if cost := uint64(n) * stakingGasTermKey; gas < cost {
			return nil, 0, ErrOutOfGas
		} else {
			gas -= cost
		}
		if !value.IsZero() {
			return revertWith(gas, errStakingNoValue)
		}
		term := new(big.Int).SetBytes(input[1:9]).Uint64()
		keys := make([]staking.TermKeyInput, n)
		for i := range keys {
			e := input[10+i*entry : 10+(i+1)*entry]
			keys[i] = staking.TermKeyInput{Seal: common.BytesToAddress(e[:20]), BLS: e[20:68], POP: e[68:164], SealSig: e[164:]}
		}
		if err := staking.RegisterTermKeys(db, p, caller, term, height, keys); err != nil {
			return revertWith(gas, err)
		}
		return nil, gas, nil
	case StakingOpEvidence:
		if gas < stakingGasEvidence {
			return nil, 0, ErrOutOfGas
		}
		gas -= stakingGasEvidence
		if !value.IsZero() {
			return revertWith(gas, errStakingNoValue)
		}
		ev, err := staking.DecodeEvidence(input[1:])
		if err != nil {
			return revertWith(gas, err)
		}
		penalty, err := staking.ReportEquivocation(db, p, caller, ev, height)
		if err != nil {
			return revertWith(gas, err)
		}
		evm.stakingLog(stakingSlashTopic, ev.Seal, penalty)
		return nil, gas, nil
	case StakingOpFault:
		if !p.FaultsOn() {
			// the operation does not exist on a chain which does not enforce the rules
			return revertWith(gas, errStakingInput)
		}
		if !value.IsZero() {
			return revertWith(gas, errStakingNoValue)
		}
		rep, err := staking.DecodeFaultReport(input[1:])
		if err != nil {
			return revertWith(gas, err)
		}
		cost := staking.FaultGas(rep)
		if gas < cost {
			return nil, 0, ErrOutOfGas
		}
		gas -= cost
		var getHash func(uint64) common.Hash
		if evm.Context.GetHash != nil {
			getHash = evm.Context.GetHash
		}
		penalty, staker, err := staking.ReportFault(db, p, caller, rep, height, getHash)
		if err != nil {
			return revertWith(gas, err)
		}
		if penalty.Sign() > 0 {
			evm.stakingLog(stakingSlashTopic, staker, penalty)
		}
		return nil, gas, nil
	case StakingOpClaim:
		cost := stakingGasClaim + stakingGasPerEntry*staking.QueueLen(db, caller)
		if gas < cost {
			return nil, 0, ErrOutOfGas
		}
		gas -= cost
		if !value.IsZero() {
			return revertWith(gas, errStakingNoValue)
		}
		if len(input) != 1 {
			return revertWith(gas, errStakingInput)
		}
		amount, _, err := staking.Claim(db, p, caller, height)
		if err != nil {
			return revertWith(gas, err)
		}
		// the account owes the coin: its balance is at least what it owes (the surplus is a donation nobody can claim)
		a, overflow := uint256.FromBig(amount)
		if overflow || db.GetBalance(staking.Address).Cmp(a) < 0 {
			return revertWith(gas, errStakingBalance)
		}
		evm.Context.Transfer(db, staking.Address, caller, a, evm.Context.BlockNumber)
		evm.stakingLog(stakingClaimTopic, caller, amount)
		return nil, gas, nil
	}
	return revertWith(gas, errStakingInput)
}

func (evm *EVM) stakingLog(topic common.Hash, staker common.Address, n *big.Int) {
	evm.StateDB.AddLog(&types.Log{
		Address:     params.ZBFTStakingAddress,
		Topics:      []common.Hash{topic, common.BytesToHash(staker.Bytes())},
		Data:        common.BigToHash(n).Bytes(),
		BlockNumber: evm.Context.BlockNumber.Uint64(),
	})
}
