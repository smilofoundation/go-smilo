package core

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// The accounts of a genesis file can hold Newton and bond it to a validator. Upstream's generated codec of the
// account forgot both fields: a genesis file lost the stake of its accounts without an error.
func TestGenesisAccountKeepsItsStake(t *testing.T) {
	validator := common.HexToAddress("0x1234")
	account := GenesisAccount{
		Balance:       big.NewInt(5),
		NewtonBalance: big.NewInt(70),
		Bonds:         map[common.Address]*big.Int{validator: big.NewInt(30)},
	}
	data, err := json.Marshal(account)
	require.NoError(t, err)

	var decoded GenesisAccount
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Equal(t, 0, account.NewtonBalance.Cmp(decoded.NewtonBalance), "newtonBalance in %s", data)
	require.Len(t, decoded.Bonds, 1, "bonds in %s", data)
	require.Equal(t, 0, big.NewInt(30).Cmp(decoded.Bonds[validator]))

	// as the operators write it
	var fromFile GenesisAlloc
	require.NoError(t, json.Unmarshal([]byte(`{"00000000000000000000000000000000000000aa":
		{"balance":"1","newtonBalance":"0x10","bonds":{"0x0000000000000000000000000000000000001234":"12"}}}`), &fromFile))
	got := fromFile[common.HexToAddress("0xaa")]
	require.Equal(t, 0, big.NewInt(16).Cmp(got.NewtonBalance))
	require.Equal(t, 0, big.NewInt(12).Cmp(got.Bonds[validator]))

	// what the contract is given at genesis
	bonds := fromFile.ToGenesisBonds()
	require.Equal(t, 0, big.NewInt(16).Cmp(bonds[common.HexToAddress("0xaa")].NewtonBalance))
	require.Equal(t, 0, big.NewInt(12).Cmp(bonds[common.HexToAddress("0xaa")].Bonds[validator]))
}
