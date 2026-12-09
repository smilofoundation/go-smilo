package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-smilo/src/blockchain/smilobft/accounts/keystore"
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

// --dev works with an account of the keystore: --password and --miner.etherbase
// name it. Before go-ethereum 1.9.18 both were ignored, the empty password was
// tried and the node stopped with "could not decrypt key with given password".
func TestDevModeWithExistingAccount(t *testing.T) {
	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	ks := keystore.NewKeyStore(filepath.Join(datadir, "keystore"), keystore.LightScryptN, keystore.LightScryptP)
	account, err := ks.NewAccount("secret")
	if err != nil {
		t.Fatal(err)
	}
	passwords := filepath.Join(datadir, "password.txt")
	if err := ioutil.WriteFile(passwords, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	geth := runGeth(t, "--dev", "--lightkdf",
		"--datadir", datadir, "--maxpeers", "0", "--port", "0",
		"--nodiscover", "--nat", "none", "--ipcdisable",
		"--password", passwords, "--miner.etherbase", account.Address.Hex(),
		"--exec", `eth.accounts.length + " " + eth.accounts[0] + " " + eth.coinbase`, "console")
	address := strings.ToLower(account.Address.Hex())
	geth.ExpectRegexp(`"1 ` + address + ` ` + address + `"`)
	geth.ExpectExit()
}

// The flags which gave GraphQL a server of its own are accepted still: a command line of
// an earlier release starts, and GraphQL is served with the HTTP-RPC server.
func TestGraphQLLegacyFlags(t *testing.T) {
	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	geth := runGeth(t, "--dev", "--lightkdf",
		"--datadir", datadir, "--maxpeers", "0", "--port", "0",
		"--nodiscover", "--nat", "none", "--ipcdisable",
		"--http", "--http.port", "0", "--graphql",
		"--graphql.addr", "127.0.0.1", "--graphql.port", "18554",
		"--exec", "eth.blockNumber", "console")
	geth.ExpectRegexp(`^0\n`)
	geth.ExpectExit()
}

// Contract code is written to the database under its own key since go-ethereum
// 1.9.20. A node which is stopped and started again on the same data has to find
// the code of a contract it holds, and has to run it.
func TestDevModeContractSurvivesRestart(t *testing.T) {
	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	args := func(script string) []string {
		return []string{"--dev", "--dev.period", "1", "--lightkdf",
			"--datadir", datadir, "--maxpeers", "0", "--port", "0",
			"--nodiscover", "--nat", "none", "--ipcdisable",
			"--exec", script, "console"}
	}
	// The creation code returns the runtime code 0x602a60005260206000f3, which answers 42.
	const runtime = "0x602a60005260206000f3"
	deploy := `var tx = eth.sendTransaction({from: eth.accounts[0], gas: 200000, gasPrice: 0, ` +
		`data: "0x600a600c600039600a6000f3602a60005260206000f3"}); admin.sleep(3); ` +
		`var a = eth.getTransactionReceipt(tx).contractAddress; a + " " + eth.getCode(a)`

	first := runGeth(t, args(deploy)...)
	_, groups := first.ExpectRegexp(`"(0x[0-9a-f]{40}) ` + runtime + `"`)
	first.ExpectExit()
	address := groups[1]

	second := runGeth(t, args(`eth.getCode("`+address+`") + " " + eth.call({to: "`+address+`"})`)...)
	second.ExpectRegexp(`"` + runtime + ` 0x[0]{62}2a"`)
	second.ExpectExit()
}

// debug.traceCall is new in go-ethereum 1.9.21. It traces a call on top of a block with
// the public and the private state of go-smilo, and the header of the block it recomputes.
func TestDevModeTraceCall(t *testing.T) {
	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	// The runtime code returns 42.
	script := `var tx = eth.sendTransaction({from: eth.accounts[0], gas: 200000, gasPrice: 0, ` +
		`data: "0x600a600c600039600a6000f3602a60005260206000f3"}); admin.sleep(3); ` +
		`var a = eth.getTransactionReceipt(tx).contractAddress; ` +
		`var latest = debug.traceCall({to: a}, "latest", {}); ` +
		`var byNumber = debug.traceCall({to: a}, web3.toHex(eth.blockNumber), {}); ` +
		`latest.failed + " " + latest.returnValue + " " + byNumber.returnValue`
	geth := runGeth(t, "--dev", "--dev.period", "1", "--lightkdf",
		"--datadir", datadir, "--maxpeers", "0", "--port", "0",
		"--nodiscover", "--nat", "none", "--ipcdisable",
		"--exec", script, "console")
	value := `0x0{62}2a`
	geth.ExpectRegexp(`"false ` + value + ` ` + value + `"`)
	geth.ExpectExit()
}
