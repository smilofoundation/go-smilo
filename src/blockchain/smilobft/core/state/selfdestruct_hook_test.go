package state

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// A self destruct tells the tracer that the code of the account is gone (go-ethereum 1.14.12, #30686).
func TestSelfDestructFiresOnCodeChange(t *testing.T) {
	state, _ := New(types.EmptyRootHash, NewDatabaseForTesting())
	addr := common.HexToAddress("0xdead")
	code := []byte{0x60, 0x00}
	state.SetCode(addr, code)

	var (
		calls    int
		gotPrev  []byte
		gotNew   []byte
		gotNewCH common.Hash
	)
	state.SetLogger(&tracing.Hooks{
		OnCodeChange: func(a common.Address, prevCodeHash common.Hash, prevCode []byte, codeHash common.Hash, c []byte) {
			calls++
			gotPrev, gotNew, gotNewCH = prevCode, c, codeHash
		},
	})
	state.SelfDestruct(addr)
	if calls != 1 || string(gotPrev) != string(code) || len(gotNew) != 0 || gotNewCH != types.EmptyCodeHash {
		t.Fatalf("OnCodeChange: %d calls, prev %x, new %x, hash %x", calls, gotPrev, gotNew, gotNewCH)
	}
	// an account without code tells nothing
	calls = 0
	other := common.HexToAddress("0xbeef")
	state.SetNonce(other, 1)
	state.SelfDestruct(other)
	if calls != 0 {
		t.Fatalf("OnCodeChange fired for an account without code")
	}
}
