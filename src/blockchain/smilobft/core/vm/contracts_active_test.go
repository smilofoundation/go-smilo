package vm

import (
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/params"
)

// ActivePrecompiles lists the precompiles of a fork. go-ethereum 1.9.24 to 1.10.1 built the
// list of Byzantium into the one of Homestead by a wrong name (#22603), so one list was empty and
// the other had too many addresses.
func TestActivePrecompilesAreTheContractsOfTheFork(t *testing.T) {
	keys := func(m map[common.Address]PrecompiledContract) []common.Address {
		var out []common.Address
		for k := range m {
			out = append(out, k)
		}
		return out
	}
	sorted := func(a []common.Address) []common.Address {
		out := append([]common.Address(nil), a...)
		sort.Slice(out, func(i, j int) bool { return out[i].Hex() < out[j].Hex() })
		return out
	}
	for name, tt := range map[string]struct {
		rules params.Rules
		want  map[common.Address]PrecompiledContract
	}{
		"homestead": {params.Rules{}, PrecompiledContractsHomestead},
		"byzantium": {params.Rules{IsByzantium: true}, PrecompiledContractsByzantium},
		"istanbul":  {params.Rules{IsByzantium: true, IsIstanbul: true}, PrecompiledContractsIstanbul},
		"berlin":    {params.Rules{IsByzantium: true, IsIstanbul: true, IsBerlin: true}, PrecompiledContractsBerlin},
	} {
		got, want := sorted(ActivePrecompiles(tt.rules)), sorted(keys(tt.want))
		if len(got) != len(want) {
			t.Errorf("%s: %d active precompiles, want %d", name, len(got), len(want))
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: active precompile %d is %x, want %x", name, i, got[i], want[i])
			}
		}
	}
}
