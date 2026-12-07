package utils

import (
	"flag"
	"testing"

	"go-smilo/src/blockchain/smilobft/node"

	"github.com/urfave/cli/v2"
)

// go-ethereum 1.10.9 removes --rpc, --rpcaddr, --rpcport, --rpccorsdomain, --rpcapi and --rpcvhosts. go-smilo
// keeps them (a command line of an operator must still do what it did): the merge of 1.10.9 took
// the code which applies them out of setHTTP and left the flags parsed and ignored.
func TestLegacyRPCFlagsStillSetTheHTTPConfig(t *testing.T) {
	set := flag.NewFlagSet("global", flag.ContinueOnError)
	set.Bool(LegacyRPCEnabledFlag.Name, false, "")
	set.String(LegacyRPCListenAddrFlag.Name, "", "")
	set.Int(LegacyRPCPortFlag.Name, 0, "")
	set.String(LegacyRPCCORSDomainFlag.Name, "", "")
	set.String(LegacyRPCApiFlag.Name, "", "")
	set.String(LegacyRPCVirtualHostsFlag.Name, "", "")
	args := []string{
		"--" + LegacyRPCEnabledFlag.Name,
		"--" + LegacyRPCListenAddrFlag.Name, "10.1.2.3",
		"--" + LegacyRPCPortFlag.Name, "18545",
		"--" + LegacyRPCCORSDomainFlag.Name, "a.example,b.example",
		"--" + LegacyRPCApiFlag.Name, "eth,net",
		"--" + LegacyRPCVirtualHostsFlag.Name, "h1,h2",
	}
	if err := set.Parse(args); err != nil {
		t.Fatal(err)
	}
	app := cli.NewApp()
	global := cli.NewContext(app, set, nil)
	ctx := cli.NewContext(app, flag.NewFlagSet("command", flag.ContinueOnError), global)

	var cfg node.Config
	setHTTP(ctx, &cfg)
	if cfg.HTTPHost != "10.1.2.3" || cfg.HTTPPort != 18545 {
		t.Errorf("--rpc, --rpcaddr, --rpcport: host %q port %d", cfg.HTTPHost, cfg.HTTPPort)
	}
	if len(cfg.HTTPCors) != 2 || cfg.HTTPCors[0] != "a.example" {
		t.Errorf("--rpccorsdomain: %v", cfg.HTTPCors)
	}
	if len(cfg.HTTPModules) != 2 || cfg.HTTPModules[1] != "net" {
		t.Errorf("--rpcapi: %v", cfg.HTTPModules)
	}
	if len(cfg.HTTPVirtualHosts) != 2 || cfg.HTTPVirtualHosts[1] != "h2" {
		t.Errorf("--rpcvhosts: %v", cfg.HTTPVirtualHosts)
	}
}
