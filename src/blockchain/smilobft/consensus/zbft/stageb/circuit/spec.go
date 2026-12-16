package circuit

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"

	"github.com/consensys/gnark/frontend"
)

// Spec is one circuit of stage B: its name (the name of its fixture), an empty circuit to compile, a witness of an honest operation
// and the source files which make its constraints (the fixture carries their hash).
type Spec struct {
	Name    string
	New     func() frontend.Circuit
	Default func() frontend.Circuit
	Files   []string
}

// Specs are the five circuits, in the order of the keys of the node.
var Specs = []Spec{
	{"register", func() frontend.Circuit { return &RegCircuit{} }, func() frontend.Circuit { w := DefaultWitness(); return &w }, []string{"core.go", "register.go"}},
	{"deposit", func() frontend.Circuit { return &DepositCircuit{} }, func() frontend.Circuit { return DefaultDeposit() }, []string{"core.go", "deposit.go"}},
	{"exit", func() frontend.Circuit { return &ExitCircuit{} }, func() frontend.Circuit { return DefaultExit() }, []string{"core.go", "exit.go"}},
	{"bond", func() frontend.Circuit { return &BondCircuit{} }, func() frontend.Circuit { return DefaultBond() }, []string{"core.go", "bond.go"}},
	{"unshield", func() frontend.Circuit { return &UnshieldCircuit{} }, func() frontend.Circuit { return DefaultUnshield() }, []string{"core.go", "unshield.go"}},
}

// Pin is the SHA-256 of the source files of a circuit, each framed by its name and length (so that moving a line from one file to
// another changes it). The node test computes the same from the same files and compares it with the fixture.
func Pin(dir string, files []string) (string, error) {
	h := sha256.New()
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return "", err
		}
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		h.Write(n[:])
		h.Write([]byte(f))
		binary.BigEndian.PutUint64(n[:], uint64(len(src)))
		h.Write(n[:])
		h.Write(src)
	}
	return string(hexOf(h.Sum(nil))), nil
}

func hexOf(b []byte) []byte {
	const digits = "0123456789abcdef"
	out := make([]byte, 2*len(b))
	for i, x := range b {
		out[2*i], out[2*i+1] = digits[x>>4], digits[x&15]
	}
	return out
}
