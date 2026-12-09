package vm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

type fakePrecompile struct{}

func (fakePrecompile) RequiredGas([]byte) uint64                  { return 1 }
func (fakePrecompile) Run(input []byte, _ uint64, _ *EVM, _ common.Address) ([]byte, error) {
	return input, nil
}

// The verifiers of the fault detector are precompiled contracts of the Tendermint chains: on another chain the same
// address is an account like any other.
func TestTendermintPrecompilesAreForTendermintChainsOnly(t *testing.T) {
	address := common.BytesToAddress([]byte{250})
	RegisterTendermintPrecompiles(map[common.Address]PrecompiledContract{address: fakePrecompile{}})
	defer func() {
		PrecompiledContractRWMutex.Lock()
		delete(tendermintPrecompiles, address)
		PrecompiledContractRWMutex.Unlock()
	}()

	newEVM := func(config *params.ChainConfig) *EVM {
		return NewEVM(BlockContext{BlockNumber: big.NewInt(1), Time: big.NewInt(1)}, TxContext{}, nil, nil, config, Config{})
	}
	tendermint := *params.TestChainConfig
	tendermint.Tendermint = &params.TendermintConfig{}
	other := *params.TestChainConfig

	p, ok := newEVM(&tendermint).precompile(address)
	require.True(t, ok, "a Tendermint chain has the precompiled contract")
	require.NotNil(t, p)

	_, ok = newEVM(&other).precompile(address)
	require.False(t, ok, "another chain does not")

	// Ethereum's own precompiled contracts stay on both
	for _, config := range []*params.ChainConfig{&tendermint, &other} {
		_, ok = newEVM(config).precompile(common.BytesToAddress([]byte{1}))
		require.True(t, ok, "ecrecover")
	}
}

// The node registers the precompiled contracts of the fault detector while the EVMs of the chain it syncs already
// run: the registry is guarded (the run with -race and a plain map crashed a node with "concurrent map read and
// map write").
func TestRegisteringTendermintPrecompilesWhileEVMsRun(t *testing.T) {
	config := *params.TestChainConfig
	config.Tendermint = &params.TendermintConfig{}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		evm := NewEVM(BlockContext{BlockNumber: big.NewInt(1), Time: big.NewInt(1)}, TxContext{}, nil, nil, &config, Config{})
		for {
			select {
			case <-done:
				return
			default:
				evm.precompile(common.BytesToAddress([]byte{249}))
			}
		}
	}()
	for i := 0; i < 2000; i++ {
		RegisterTendermintPrecompiles(map[common.Address]PrecompiledContract{common.BytesToAddress([]byte{byte(i%5 + 240)}): fakePrecompile{}})
	}
	close(done)
	<-finished
	PrecompiledContractRWMutex.Lock()
	for i := 240; i < 245; i++ {
		delete(tendermintPrecompiles, common.BytesToAddress([]byte{byte(i)}))
	}
	PrecompiledContractRWMutex.Unlock()
}

// An EVM which has its precompiled contracts set (eth_simulateV1) has only those. The set it gives for that is
// the one it has: on a Tendermint chain the contracts of the protocol are in it, so that the calls to the
// Autonity contracts still work when the set is passed back.
func TestSetPrecompiles(t *testing.T) {
	address := common.BytesToAddress([]byte{251})
	RegisterTendermintPrecompiles(map[common.Address]PrecompiledContract{address: fakePrecompile{}})
	defer func() {
		PrecompiledContractRWMutex.Lock()
		delete(tendermintPrecompiles, address)
		PrecompiledContractRWMutex.Unlock()
	}()
	newEVM := func(config *params.ChainConfig) *EVM {
		return NewEVM(BlockContext{BlockNumber: big.NewInt(1), Time: big.NewInt(1)}, TxContext{}, nil, nil, config, Config{})
	}
	tendermint := *params.TestChainConfig
	tendermint.Tendermint = &params.TendermintConfig{}
	other := *params.TestChainConfig

	ecrecover := common.BytesToAddress([]byte{1})
	for name, config := range map[string]*params.ChainConfig{"tendermint": &tendermint, "other": &other} {
		evm := newEVM(config)
		set := evm.ActivePrecompiledContracts()
		_, has := set[ecrecover]
		require.True(t, has, "%s: ecrecover is in the set", name)
		_, has = set[address]
		require.Equal(t, config.Tendermint != nil, has, "%s: contract of the protocol in the set", name)
		_, has = set[checkEnodeAddress]
		require.Equal(t, config.Tendermint != nil, has, "%s: checkEnode in the set", name)
		// it is a copy
		delete(set, ecrecover)
		_, ok := evm.precompile(ecrecover)
		require.True(t, ok, "%s: the set is a copy", name)
		// the same set gives the same precompiled contracts
		evm.SetPrecompiles(evm.ActivePrecompiledContracts())
		for addr := range evm.ActivePrecompiledContracts() {
			_, ok := evm.precompile(addr)
			require.True(t, ok, "%s: %x after SetPrecompiles", name, addr)
		}
		_, ok = evm.precompile(address)
		require.Equal(t, config.Tendermint != nil, ok, "%s: contract of the protocol after SetPrecompiles", name)
		// a set which has less has less, also for the contracts of the protocol
		evm.SetPrecompiles(PrecompiledContracts{ecrecover: &ecrecover_{}})
		_, ok = evm.precompile(address)
		require.False(t, ok, "%s: removed contract is gone", name)
		_, ok = evm.precompile(common.BytesToAddress([]byte{2}))
		require.False(t, ok, "%s: sha256 is gone", name)
	}
}

type ecrecover_ = ecrecover
