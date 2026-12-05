package vm

import (
	"errors"
	"net"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// checkEnodeAddress is where the Autonity Contract expects the enode check, see
// contracts/autonity_tendermint_0120/contract/contracts/Precompiled.sol.
var checkEnodeAddress = common.BytesToAddress([]byte{255})

// autonityContractAddress is where the protocol deploys the Autonity Contract
// from the zero address, see contracts/autonity_tendermint_0120.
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

func (c *checkEnode) Run(input []byte, _ uint64) ([]byte, error) {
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
		if addr == checkEnodeAddress {
			return &checkEnode{}, true
		}
		PrecompiledContractRWMutex.RLock()
		defer PrecompiledContractRWMutex.RUnlock()
		if p, ok := tendermintPrecompiles[addr]; ok {
			return p, true
		}
	}
	return nil, false
}
