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
	require.Len(t, bonds, 1)
	require.Equal(t, common.HexToAddress("0xaa"), bonds[0].Staker)
	require.Equal(t, 0, big.NewInt(16).Cmp(bonds[0].NewtonBalance))
	require.Len(t, bonds[0].Bonds, 1)
	require.Equal(t, validator, bonds[0].Bonds[0].Validator)
	require.Equal(t, 0, big.NewInt(12).Cmp(bonds[0].Bonds[0].Amount))
}

// The Autonity contract ends up in the same state on every node only if the bonds are given to it in the same order: a map has
// none, so the accounts and the validators of each account are sorted (Autonity 0.14.0).
func TestGenesisBondsAreSorted(t *testing.T) {
	alloc := GenesisAlloc{}
	for i := 0; i < 40; i++ {
		bonds := map[common.Address]*big.Int{}
		for j := 0; j < 10; j++ {
			bonds[common.BigToAddress(big.NewInt(int64(1000*i + 7*j + 1)))] = big.NewInt(int64(j + 1))
		}
		alloc[common.BigToAddress(big.NewInt(int64(i*13+1)))] = GenesisAccount{NewtonBalance: big.NewInt(int64(i + 1)), Bonds: bonds}
	}
	first := alloc.ToGenesisBonds()
	require.Len(t, first, 40)
	for run := 0; run < 20; run++ {
		again := alloc.ToGenesisBonds()
		require.Equal(t, first, again, "the bonds come in another order")
	}
	for i := 1; i < len(first); i++ {
		require.True(t, first[i-1].Staker.String() < first[i].Staker.String(), "stakers are not sorted")
	}
	for _, bond := range first {
		require.Len(t, bond.Bonds, 10)
		for i := 1; i < len(bond.Bonds); i++ {
			require.True(t, bond.Bonds[i-1].Validator.String() < bond.Bonds[i].Validator.String(), "validators are not sorted")
		}
	}
}
