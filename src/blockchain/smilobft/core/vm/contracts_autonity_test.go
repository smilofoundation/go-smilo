package vm

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

const testEnode = "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303"

// The Autonity Contract (0.10.1) passes the enode string as it is and reads an address and an
// error flag (two words) back.
func TestCheckEnode(t *testing.T) {
	c := &checkEnode{}
	out, err := c.Run([]byte(testEnode), 0, nil, common.Address{})
	require.NoError(t, err)
	require.Len(t, out, 64)
	node, perr := enode.ParseV4(testEnode)
	require.NoError(t, perr)
	require.Equal(t, crypto.PubkeyToAddress(*node.Pubkey()).Bytes(), out[:20], "the address of the node comes first")
	require.Equal(t, false32Byte, out[32:], "no error")

	// host names are accepted without being resolved
	out, err = c.Run([]byte(strings.Replace(testEnode, "172.25.0.11", "node.invalid", 1)), 0, nil, common.Address{})
	require.NoError(t, err)
	require.Equal(t, false32Byte, out[32:])

	// an enode which does not parse is an answer with the error flag, not a failure of the call
	out, err = c.Run([]byte("enode://nokey@1.2.3.4:1"), 0, nil, common.Address{})
	require.NoError(t, err)
	require.Len(t, out, 64)
	require.Equal(t, make([]byte, 32), out[:32])
	require.Equal(t, true32Byte, out[32:])

	// bad input from any caller is an error, never a panic
	for _, input := range [][]byte{nil, {}, make([]byte, maxEnodeInput+1)} {
		_, err = c.Run(input, 0, nil, common.Address{})
		require.Error(t, err)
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
