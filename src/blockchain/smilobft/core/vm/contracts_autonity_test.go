package vm

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

const testEnode = "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303"

// abiString lays out the input as the contract passes it: a length word, then data.
func abiString(s string) []byte {
	input := make([]byte, 192)
	input[31] = byte(len(s))
	copy(input[32:], s)
	return input
}

func TestCheckEnode(t *testing.T) {
	c := &checkEnode{}

	out, err := c.Run(abiString(testEnode))
	require.NoError(t, err)
	require.Equal(t, true32Byte, out)

	// host names are accepted without being resolved
	out, err = c.Run(abiString(strings.Replace(testEnode, "172.25.0.11", "node.invalid", 1)))
	require.NoError(t, err)
	require.Equal(t, true32Byte, out)

	// bad input from any caller is an error, never a panic
	for _, input := range [][]byte{nil, {}, abiString("enode://nokey@1.2.3.4:1"), make([]byte, maxEnodeInput+1)} {
		out, err = c.Run(input)
		require.Error(t, err)
		require.Equal(t, false32Byte, out)
	}
}

// The precompile must not change the behaviour of non Tendermint chains.
func TestCheckEnodeOnlyOnTendermint(t *testing.T) {
	address := common.BytesToAddress([]byte{255})

	other := &EVM{chainConfig: &params.ChainConfig{Sport: &params.SportConfig{}}}
	p, ok := other.precompile(address)
	require.False(t, ok)
	require.Nil(t, p)

	tendermint := &EVM{chainConfig: &params.ChainConfig{Tendermint: &params.TendermintConfig{}}}
	p, ok = tendermint.precompile(address)
	require.True(t, ok)
	require.IsType(t, &checkEnode{}, p)
}

// The Autonity Contract is larger than the limit for user contracts.
func TestAutonityContractCodeSize(t *testing.T) {
	var zero, user common.Address = common.Address{}, common.BytesToAddress([]byte{1})
	tendermint := &EVM{chainConfig: &params.ChainConfig{Tendermint: &params.TendermintConfig{}}, Context: BlockContext{BlockNumber: big.NewInt(0)}}
	other := &EVM{chainConfig: &params.ChainConfig{Sport: &params.SportConfig{}}, Context: BlockContext{BlockNumber: big.NewInt(0)}}

	require.Equal(t, params.MaxAutonityCodeSize, tendermint.maxCodeSize(zero, autonityContractAddress))

	require.Equal(t, params.MaxCodeSize, tendermint.maxCodeSize(user, autonityContractAddress))
	require.Equal(t, params.MaxCodeSize, tendermint.maxCodeSize(zero, crypto.CreateAddress(zero, 1)))
	require.Equal(t, params.MaxCodeSize, other.maxCodeSize(zero, autonityContractAddress))
}
