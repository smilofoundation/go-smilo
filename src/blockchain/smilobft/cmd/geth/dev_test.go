package main

import (
	"os"
	"testing"
)

// On the --dev chain, whose Clique refuses empty blocks, a transaction gets a
// block sealed. It did not from at least v1.9.7.4 to v1.9.13.0.
func TestDevModeMinesTransactions(t *testing.T) {
	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	const script = `
var send = function () {
	var hash = eth.sendTransaction({from: eth.accounts[0], to: "0x00000000000000000000000000000000000000a2", value: 1, gasPrice: 0});
	for (var i = 0; i < 100 && !eth.getTransactionReceipt(hash); i++) { admin.sleep(0.1); }
	return eth.getTransactionReceipt(hash) ? "mined" : "stuck";
};
send() + " " + send() + " in block " + eth.blockNumber`

	geth := runGeth(t, "--dev", "--lightkdf",
		"--datadir", datadir, "--maxpeers", "0", "--port", "0",
		"--nodiscover", "--nat", "none", "--ipcdisable",
		"--exec", script, "console")
	geth.ExpectRegexp(`"mined mined in block 2"`)
	geth.ExpectExit()
}
