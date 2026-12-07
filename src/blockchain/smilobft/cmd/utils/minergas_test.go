package utils

import (
	"flag"
	"testing"

	"go-smilo/src/blockchain/smilobft/miner"

	"github.com/urfave/cli/v2"
)

// go-ethereum 1.10.7 deprecates --miner.gastarget and drops the gas floor of the miner. go-smilo keeps
// its floor and its ceiling: the two flags must set them (the merge of 1.10.7 took the handling of
// --miner.gastarget out, and only a comparison of the flags of the two binaries showed it).
func TestMinerGasFlagsSetTheFloorAndTheCeiling(t *testing.T) {
	set := flag.NewFlagSet("global", flag.ContinueOnError)
	set.Uint64(MinerGasTargetFlag.Name, 0, "")
	set.Uint64(MinerGasLimitFlag.Name, 0, "")
	if err := set.Parse([]string{"--" + MinerGasTargetFlag.Name, "123456789", "--" + MinerGasLimitFlag.Name, "234567890"}); err != nil {
		t.Fatal(err)
	}
	app := cli.NewApp()
	global := cli.NewContext(app, set, nil)
	ctx := cli.NewContext(app, flag.NewFlagSet("command", flag.ContinueOnError), global)

	var cfg miner.Config
	setMiner(ctx, &cfg)
	if cfg.GasFloor != 123456789 {
		t.Errorf("--miner.gastarget: gas floor %d, want 123456789", cfg.GasFloor)
	}
	if cfg.GasCeil != 234567890 {
		t.Errorf("--miner.gaslimit: gas ceiling %d, want 234567890", cfg.GasCeil)
	}
}
