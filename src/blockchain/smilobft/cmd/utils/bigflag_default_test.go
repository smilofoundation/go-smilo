package utils

import (
	"math/big"
	"testing"

	"gopkg.in/urfave/cli.v1"
)

// A BigFlag keeps the default which it is declared with. go-ethereum 1.10.18 made every BigFlag start from zero, and
// --minblocksemptymining (20,000,000 for the Sport, SportDAO and Istanbul chains) became 0: no empty block was made, and
// a network which waits for transactions to make its first block never made one.
func TestBigFlagKeepsItsDefault(t *testing.T) {
	flag := BigFlag{Name: "bigtest", Usage: "test", Value: big.NewInt(20000000)}
	noDefault := BigFlag{Name: "nodefault", Usage: "test"}

	run := func(args ...string) (given, none *big.Int, set bool) {
		app := cli.NewApp()
		app.Flags = []cli.Flag{flag, noDefault}
		app.Action = func(ctx *cli.Context) error {
			given, none, set = GlobalBig(ctx, "bigtest"), GlobalBig(ctx, "nodefault"), ctx.GlobalIsSet("bigtest")
			return nil
		}
		if err := app.Run(append([]string{"test"}, args...)); err != nil {
			t.Fatal(err)
		}
		return
	}

	// each run declares the flag again: the first run must not leave a changed default behind for the next one
	if given, none, set := run("--bigtest", "7"); given.Cmp(big.NewInt(7)) != 0 || !set || none.Sign() != 0 {
		t.Fatalf("with a value: got %v (set %v), a flag without a default has %v", given, set, none)
	}
	if given, none, set := run(); given.Cmp(big.NewInt(20000000)) != 0 || set || none.Sign() != 0 {
		t.Fatalf("without a value: got %v (set %v), want the default 20000000; a flag without a default has %v", given, set, none)
	}
}
