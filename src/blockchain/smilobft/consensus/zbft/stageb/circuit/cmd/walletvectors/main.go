// walletvectors makes the scenario of the cross-implementation test of the wallet (see package vectors).
//
//	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && GOFLAGS=-mod=mod go run ./cmd/walletvectors ../testdata/wallet_key.json ../testdata/wallet_scenario.json
//
// It runs in the directory of the circuits. The proofs are random: a new file has other proofs, and checks the same.
package main

import (
	"fmt"
	"os"

	"go-smilo-stageb-circuit/wallet/vectors"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Println("usage: walletvectors <key.json of smiloutils zbftstageb keygen> <scenario.json>")
		os.Exit(2)
	}
	if err := vectors.Generate(os.Args[2], os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
