// gen makes the test fixtures of the node from the register circuit: a proof with its verifying key and public inputs (a single party
// setup: a test key, never to be used on a chain) and the test vectors of the Poseidon2 compression.
//
//	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && go run ./cmd/gen ../testdata
//
// It runs in the directory of circuit.go: the fixture carries the hash of that file.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"

	"go-smilo-stageb-circuit"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Println("usage: gen <testdata directory>")
		os.Exit(2)
	}
	dir := os.Args[1]
	var cir circuit.RegCircuit
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, &cir)
	check(err)
	a := circuit.DefaultWitness()
	full, err := frontend.NewWitness(&a, ecc.BN254.ScalarField())
	check(err)
	pub, err := full.Public()
	check(err)
	pk, vk, err := groth16.Setup(ccs)
	check(err)
	proof, err := groth16.Prove(ccs, pk, full)
	check(err)
	check(groth16.Verify(proof, vk, pub))
	circuit.ExportFixture(filepath.Join(dir, "register.json"), proof, vk, pub, &a)
	circuit.WriteVectors(filepath.Join(dir, "poseidon2_vectors.json"))
	fmt.Printf("constraints %d, public %d\n", ccs.GetNbConstraints(), ccs.GetNbPublicVariables()-1)
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
