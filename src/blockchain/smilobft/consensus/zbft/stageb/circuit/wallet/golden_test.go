package wallet

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// The answers of the node, as the node's own test wrote them (consensus/zbft/stageb/testdata/wallet_rpc_golden.json, from
// TestStageBWalletGolden): the wallet reads them with its own types, so a renamed field or another format of a quantity fails here, and
// what the node computed (the domain, the root of a list, the accumulator) is what the wallet computes from the same data.
func TestRPCShapesAreTheNodes(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/wallet_rpc_golden.json")
	require.NoError(t, err)
	var g struct {
		Info    rpcInfo
		Genesis rpcGenesis
		Records rpcRecords
		Roots   struct {
			rpcBlock
			Roots []string `json:"roots"`
		}
	}
	require.NoError(t, json.Unmarshal(raw, &g))
	// every field the wallet reads is there
	var nonEmpty func(v reflect.Value, path string)
	nonEmpty = func(v reflect.Value, path string) {
		switch v.Kind() {
		case reflect.String:
			require.NotEmpty(t, v.String(), path)
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				nonEmpty(v.Field(i), path+"."+v.Type().Field(i).Name)
			}
		case reflect.Slice:
			require.NotZero(t, v.Len(), path)
			for i := 0; i < v.Len(); i++ {
				nonEmpty(v.Index(i), path)
			}
		case reflect.Ptr:
			require.False(t, v.IsNil(), path)
			nonEmpty(v.Elem(), path)
		}
	}
	nonEmpty(reflect.ValueOf(g.Info), "info")
	nonEmpty(reflect.ValueOf(g.Genesis), "genesis")
	nonEmpty(reflect.ValueOf(g.Records), "records")
	nonEmpty(reflect.ValueOf(g.Roots), "roots")

	// the domain of the chain (1337) is h(11, chain id)
	require.Equal(t, g.Info.Domain, Hex(circuit.Hash(fe(11), fe(1337))))
	// the quantities are hex: they turn into the decimal the wallet keeps
	size, err := hexDec(g.Info.SeatSize)
	require.NoError(t, err)
	require.Equal(t, "1000", size)
	floor, err := hexDec(g.Info.SeatFloor)
	require.NoError(t, err)
	require.Equal(t, "800", floor)

	// the genesis notes make the root of the node (seven leaves, the tree of the node)
	tree := NewTree(NoteDepth)
	for _, n := range g.Genesis.Notes {
		e, err := ParseElem(n)
		require.NoError(t, err)
		require.NoError(t, tree.Append(e))
	}
	require.Equal(t, g.Info.NoteRoot, Hex(tree.Root()), "the tree of the node and the tree of the wallet")

	// the records of the term 0 make the root the node says, and the roots of the two terms the accumulator
	var list []Record
	for _, r := range g.Records.Records {
		reward, err := hexDec(r.Reward)
		require.NoError(t, err)
		rate, err := hexU(r.Rate)
		require.NoError(t, err)
		list = append(list, Record{KeyHash: r.KeyHash, Reward: reward, Rate: rate})
	}
	require.NotEmpty(t, list)
	lt := NewTree(VerdictDepth)
	for _, r := range list {
		leaf, err := r.leaf()
		require.NoError(t, err)
		require.NoError(t, lt.Append(leaf))
	}
	require.NotNil(t, g.Records.Root)
	require.Equal(t, *g.Records.Root, Hex(lt.Root()), "the list the node closed and the list the wallet makes from its records")
	require.Equal(t, g.Roots.Roots[0], *g.Records.Root)
	acc := NewTree(AccDepth)
	for _, r := range g.Roots.Roots {
		e, err := ParseElem(r)
		require.NoError(t, err)
		require.NoError(t, acc.Append(e))
	}
	require.Len(t, g.Roots.Roots, 2)
	require.Equal(t, g.Info.VerdictAcc, Hex(acc.Root()), "the accumulator of the node and the one of the wallet")
}
