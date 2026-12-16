// gen makes the test fixtures of the node from the five circuits (register, deposit, exit, bond, unshield): a proof with its verifying key and public inputs (a single party
// setup: a test key, never to be used on a chain) and the test vectors of the Poseidon2 compression.
//
//	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && go run ./cmd/gen ../testdata
//
// It runs in the directory of the circuits: each fixture carries the hash of the files of its circuit.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"go-smilo-stageb-circuit"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Println("usage: gen <testdata directory>")
		os.Exit(2)
	}
	dir := os.Args[1]
	for _, spec := range circuit.Specs {
		n, pub, err := circuit.ExportFixture(dir, spec)
		check(err)
		fmt.Printf("%-9s constraints %6d, public inputs %d\n", spec.Name, n, pub)
	}
	circuit.WriteVectors(filepath.Join(dir, "poseidon2_vectors.json"))
	circuit.WriteVerdictLists(filepath.Join(dir, "verdict_lists.json"))
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
