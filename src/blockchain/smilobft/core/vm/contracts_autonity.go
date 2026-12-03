package vm

import (
	"bytes"
	"errors"
	"fmt"
	"net"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// checkEnodeAddress is where the Autonity Contract expects the enode check, see
// contracts/autonity_tendermint_070/contract/contracts/Precompiled.sol.
var checkEnodeAddress = common.BytesToAddress([]byte{255})

// autonityContractAddress is where the protocol deploys the Autonity Contract
// from the zero address, see contracts/autonity_tendermint_070.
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
// 192 bytes, and the gas cost doesn't depend on the size of the input.
const maxEnodeInput = 1024

var (
	errEmptyEnode    = errors.New("invalid enode - empty")
	errOversizeEnode = errors.New("invalid enode - input too long")
)

// checkEnode implemented as a native contract. It only validates the syntax of
// the enode URL: the result has to be the same on every node, so host names are
// never resolved through DNS here.
type checkEnode struct{}

func (c *checkEnode) RequiredGas(_ []byte) uint64 {
	return params.EnodeCheckGas
}

func (c *checkEnode) Run(input []byte) ([]byte, error) {
	// Any account can call a precompile, so bad input must never panic.
	if len(input) == 0 {
		return false32Byte, errEmptyEnode
	}
	if len(input) > maxEnodeInput {
		return false32Byte, errOversizeEnode
	}
	// The input is an ABI encoded string: skip the length word and the padding.
	if start := bytes.Index(input, []byte("enode:")); start != -1 {
		input = input[start:]
	}
	if end := bytes.IndexByte(input, 0); end != -1 {
		input = input[:end]
	}
	nodeStr := string(input)

	noResolve := func(string) ([]net.IP, error) {
		return []net.IP{{127, 0, 0, 1}}, nil
	}
	if _, err := enode.ParseV4CustomResolve(nodeStr, noResolve); err != nil {
		return false32Byte, fmt.Errorf("invalid enode %q: %v", nodeStr, err)
	}
	return true32Byte, nil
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
	if addr == checkEnodeAddress && evm.chainConfig.Tendermint != nil {
		return &checkEnode{}, true
	}
	return nil, false
}
