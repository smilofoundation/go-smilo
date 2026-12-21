//go:build linux
// +build linux

package e2e

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/keystore"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/rpc"
)

const (
	validators  = 4
	chainID     = 2017
	keyPassword = "e2e"
	// PUSH1 42, PUSH1 0, SSTORE, then return a single STOP byte as runtime code
	storeContract = "0x602a600055600060005360016000f3"
)

type node struct {
	dir           string
	address       common.Address
	key           *ecdsa.PrivateKey
	blsKey        blst.SecretKey // the consensus key of a Tendermint validator
	p2pPort       int
	acnPort       int // the consensus network (ACN) of a Tendermint chain
	rpcPort       int
	bbPort        int
	publicKey     string // blackbox public key, the privateFor identifier
	client        *rpc.Client
	stopGeth      func()   // stops the geth process of the node
	interruptGeth func()   // asks it to end and waits (it writes its state)
	gethArgs      []string // what it was started with
}

// network is a set of validators with their private transaction managers.
type network struct {
	t     *testing.T
	root  string
	dir   string
	geth  string
	nodes []*node
	stops []func()
	// extraArgs are added to the command line of every geth of startValidators
	extraArgs []string
	// nodeArgs are added to the command line of the geth of one node (its index and node)
	nodeArgs    func(i int, n *node) []string
	genesisFile string                    // the genesis file the validators were started with
	zbftExtra   map[string]interface{}    // more keys of the "zbft" config of the genesis of startTermNetwork (a test of the rewards)
	termsAhead  uint64                    // startTermNetwork also gives every node the keys of this many terms after the term 1 (their registration is the test's)
	extraAlloc  map[common.Address]string // accounts of the genesis of startTermNetwork which are no node's (a staker which has SmiloPay from the start): address -> balance
	// nodeGeth and nodeEnv choose the binary and add environment variables for one node (the byzantine node of a test)
	nodeGeth func(i int) string
	nodeEnv  func(i int) []string
	// stopVault and startVault take the private transaction manager of one node down and up again
	stopVault  func(i int)
	startVault func(i int)
}

func (n *network) stop() {
	for i := len(n.stops) - 1; i >= 0; i-- {
		n.stops[i]()
	}
	if n.t.Failed() {
		n.t.Logf("node and blackbox logs are kept in %s", n.dir)
		// on CI the log lines are all there is to see
		logs, _ := filepath.Glob(filepath.Join(n.dir, "n*", "*.log"))
		for _, log := range logs {
			n.t.Logf("== end of %s:\n%s", strings.TrimPrefix(log, n.dir), lastLines(log, 15))
		}
		return
	}
	os.RemoveAll(n.dir)
}

func lastLines(file string, n int) string {
	data, err := ioutil.ReadFile(file)
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// newNetwork builds geth, makes the keys of the nodes and starts their vaults.
func newNetwork(t *testing.T) *network {
	return newNetworkOf(t, validators)
}

// defaultVault is the release of Smilo-blackbox which the networks run: v2.0.2 keeps the key of a raw transaction (#299).
const defaultVault = "blackbox-v2-2"

// newNetworkOf is newNetwork with another number of nodes.
func newNetworkOf(t *testing.T, size int) *network {
	return newNetworkWithVault(t, size, defaultVault)
}

// newNetworkWithVault is newNetworkOf with a release of the vault of build/third-party.
func newNetworkWithVault(t *testing.T, size int, vault string) *network {
	if os.Getenv("TEST_MODE") != "blackbox" {
		t.Skip("set TEST_MODE=blackbox to run")
	}
	_, file, _, _ := runtime.Caller(0)
	root, err := filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", ".."))
	require.NoError(t, err)

	// unix socket paths are limited to about 100 characters, keep the directory short
	dir, err := ioutil.TempDir("", "tm")
	require.NoError(t, err)
	nw := &network{t: t, root: root, dir: dir}
	// registered here, so that a failed set up also stops what it started
	t.Cleanup(nw.stop)

	nw.geth = filepath.Join(dir, "geth")
	run(t, root, "go", "build", "-o", nw.geth, "./src/blockchain/smilobft/cmd/geth")
	blackbox := filepath.Join(root, "build", "third-party", vault)

	nodes := make([]*node, size)
	ports := freePorts(t, 4*size)
	for i := range nodes {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		blsKey, err := blst.RandKey()
		require.NoError(t, err)
		nodes[i] = &node{
			dir:     filepath.Join(dir, fmt.Sprintf("n%d", i)),
			key:     key,
			blsKey:  blsKey,
			address: crypto.PubkeyToAddress(key.PublicKey),
			p2pPort: ports[4*i],
			rpcPort: ports[4*i+1],
			bbPort:  ports[4*i+2],
			acnPort: ports[4*i+3],
		}
		require.NoError(t, os.MkdirAll(nodes[i].dir, 0700))
	}

	// Private transaction managers
	for i, n := range nodes {
		run(t, n.dir, blackbox, "--generate-keys=key")
		pub, err := ioutil.ReadFile(filepath.Join(n.dir, "key.pub"))
		require.NoError(t, err)
		n.publicKey = strings.TrimSpace(string(pub))
		writeBlackboxConfig(t, nodes, i)
	}
	restart := make([]func(), len(nodes))
	halt := make([]func(), len(nodes))
	for i, n := range nodes {
		n := n
		var stop func()
		halt[i] = func() {
			if stop != nil {
				stop()
				stop = nil
			}
		}
		restart[i] = func() {
			if stop != nil {
				stop()
			}
			stop = start(t, n.dir, "blackbox.log", nil, blackbox, "--configfile="+filepath.Join(n.dir, "bb.json"))
		}
		restart[i]()
		nw.stops = append(nw.stops, halt[i])
	}
	// blackbox can delete its own socket while it starts: it creates the socket
	// in a goroutine, and a deferred removal of the same path may run after that.
	// It keeps running without one, so it is started again.
	for i, n := range nodes {
		socket := filepath.Join(n.dir, "bb.ipc")
		for attempt := 1; !appears(socket, 10*time.Second); attempt++ {
			require.True(t, attempt < 3, "no blackbox socket %s", socket)
			t.Logf("no blackbox socket %s, starting blackbox again", socket)
			restart[i]()
		}
	}

	nw.stopVault = func(i int) { halt[i]() }
	nw.startVault = func(i int) {
		socket := filepath.Join(nodes[i].dir, "bb.ipc")
		require.NoError(t, os.RemoveAll(socket))
		restart[i]()
		for attempt := 1; !appears(socket, 10*time.Second); attempt++ {
			require.True(t, attempt < 3, "no blackbox socket %s", socket)
			restart[i]()
		}
	}

	nw.nodes = nodes
	return nw
}

// appears reports whether a file shows up within the timeout, and is still
// there a moment later.
func appears(path string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			time.Sleep(500 * time.Millisecond)
			_, err = os.Stat(path)
			return err == nil
		}
	}
	return false
}

// usesSnapshot reports which nodes read their state from a snapshot: every
// second one. go-smilo's snapshot accounts hold SmiloPay, and a node which got it
// wrong would no longer agree with the others.
func usesSnapshot(node int) bool {
	return node%2 == 1
}

// startValidators initialises the nodes with the genesis file and starts them.
func (nw *network) startValidators(genesis, rpcAPI string) {
	t, root, dir, geth, nodes := nw.t, nw.root, nw.dir, nw.geth, nw.nodes
	nw.genesisFile = genesis
	password := filepath.Join(dir, "password")
	tendermint := genesisIsTendermint(t, genesis)
	require.NoError(t, ioutil.WriteFile(password, []byte(keyPassword), 0600))
	for i, n := range nodes {
		ks := keystore.NewKeyStore(filepath.Join(n.dir, "keystore"), keystore.LightScryptN, keystore.LightScryptP)
		_, err := ks.ImportECDSA(n.key, keyPassword)
		require.NoError(t, err)
		require.NoError(t, ioutil.WriteFile(filepath.Join(n.dir, "nodekey"), []byte(fmt.Sprintf("%x", crypto.FromECDSA(n.key))), 0600))
		require.NoError(t, autcrypto.SaveAutonityKeys(filepath.Join(n.dir, "autonitykeys"), n.key, n.blsKey))
		run(t, root, geth, "--datadir", n.dir, "init", genesis)
		if !tendermint {
			// where a node started with --nodekey looks for its BLS key (HotStuff with BLS certificates)
			require.NoError(t, os.MkdirAll(filepath.Join(n.dir, "geth"), 0700))
			require.NoError(t, autcrypto.SaveAutonityKeys(filepath.Join(n.dir, "geth", "autonitykeys"), n.key, n.blsKey))
		}

		// A Tendermint chain takes the node key and the consensus key from one file (Autonity 0.13.0).
		// The other engines keep the node key file of the earlier releases, which the node still reads.
		keys := []string{"--nodekey", filepath.Join(n.dir, "nodekey")}
		if tendermint {
			keys = []string{"--autonitykeys", filepath.Join(n.dir, "autonitykeys"), "--consensus.port", fmt.Sprint(n.acnPort)}
		}
		args := append([]string{"--datadir", n.dir}, keys...)
		args = append(args,
			"--networkid", fmt.Sprint(chainID),
			"--port", fmt.Sprint(n.p2pPort), "--nat", "none", "--nodiscover",
			"--rpc", "--rpcaddr", "127.0.0.1", "--rpcport", fmt.Sprint(n.rpcPort), "--rpcapi", rpcAPI,
			"--ipcdisable", "--nousb", "--syncmode", "full",
			"--unlock", n.address.Hex(), "--password", password, "--allow-insecure-unlock",
			"--etherbase", n.address.Hex(), "--mine", "--miner.threads", "1",
		)
		if usesSnapshot(i) {
			args = append(args, "--snapshot")
		}
		args = append(args, nw.extraArgs...)
		if nw.nodeArgs != nil {
			args = append(args, nw.nodeArgs(i, n)...)
		}
		bin, env := geth, []string{"PRIVATE_CONFIG=" + filepath.Join(n.dir, "bb.ipc")}
		if nw.nodeGeth != nil && nw.nodeGeth(i) != "" {
			bin = nw.nodeGeth(i)
		}
		if nw.nodeEnv != nil {
			env = append(env, nw.nodeEnv(i)...)
		}
		stop, interrupt := startCmd(t, n.dir, "geth.log", env, bin, args...)
		n.stopGeth, n.interruptGeth, n.gethArgs = stop, interrupt, args
		nw.stops = append(nw.stops, stop)
	}
	for _, n := range nodes {
		n := n
		eventually(t, 60*time.Second, "rpc endpoint", func() error {
			client, err := rpc.Dial(fmt.Sprintf("http://127.0.0.1:%d", n.rpcPort))
			if err != nil {
				return err
			}
			n.client = client
			_, err = blockNumber(client)
			return err
		})
	}
}

// restartGeth stops the geth process of a node and starts it again with the same arguments on a new genesis file (`geth init` on the
// same data directory: the config of the chain is the one which changes, as it does when operators agree on a fork).
func (nw *network) restartGeth(i int, genesis string) {
	t, n := nw.t, nw.nodes[i]
	n.interruptGeth()
	run(t, nw.root, nw.geth, "--datadir", n.dir, "init", genesis)
	bin, env := nw.geth, []string{"PRIVATE_CONFIG=" + filepath.Join(n.dir, "bb.ipc")}
	if nw.nodeGeth != nil && nw.nodeGeth(i) != "" {
		bin = nw.nodeGeth(i)
	}
	if nw.nodeEnv != nil {
		env = append(env, nw.nodeEnv(i)...)
	}
	stop, interrupt := startCmd(t, n.dir, "geth-restart.log", env, bin, n.gethArgs...)
	n.stopGeth, n.interruptGeth = stop, interrupt
	nw.stops = append(nw.stops, stop)
	eventually(t, 60*time.Second, "rpc endpoint after the restart", func() error {
		_, err := blockNumber(n.client)
		return err
	})
}

func TestTendermintPrivateTransactions(t *testing.T) {
	nw := newNetwork(t)
	nw.startValidators(writeGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,tendermint,admin")
	nodes := nw.nodes

	// The chain starts and produces blocks
	waitForBlock(t, nodes, 3)

	checkTransactions(t, nodes)
}

// checkTransactions sends public and private transactions through a running
// network, and checks that all nodes agree on the chain afterwards.
func checkTransactions(t *testing.T, nodes []*node) {
	t.Helper()
	// A public transaction
	recipient := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	sendAndWait(t, nodes, 0, map[string]interface{}{
		"from": nodes[0].address, "to": recipient, "value": "0x2a", "gas": "0x5208", "gasPrice": "0x3b9aca00",
	})
	for i, n := range nodes {
		var balance hexutil.Big
		require.NoError(t, n.client.Call(&balance, "eth_getBalance", recipient, "latest"))
		require.Equal(t, int64(42), balance.ToInt().Int64(), "balance on node %d", i)
	}

	// A private contract between node 0 and node 1. The vaults need to know each
	// other's keys first, which takes a few seconds after they start.
	private := map[string]interface{}{
		"from": nodes[0].address, "data": storeContract, "gas": "0x30d40", "gasPrice": "0x0",
		"privateFor": []string{nodes[1].publicKey},
	}
	receipt := sendAndWait(t, nodes, 0, private)
	require.NotNil(t, receipt.ContractAddress)

	for i, n := range nodes {
		participant := i < 2
		var value, code hexutil.Bytes
		require.NoError(t, n.client.Call(&value, "eth_getStorageAt", receipt.ContractAddress, "0x0", "latest"))
		require.NoError(t, n.client.Call(&code, "eth_getCode", receipt.ContractAddress, "latest"))
		if participant {
			require.Equal(t, int64(42), common.BytesToHash(value).Big().Int64(), "private state on node %d", i)
			require.Equal(t, 1, len(code), "private code on node %d", i)
		} else {
			require.Equal(t, common.Hash{}, common.BytesToHash(value), "node %d must not see the private state", i)
			require.Len(t, code, 0, "node %d must not see the private code", i)
		}
	}

	// Value to an account which does not exist yet can be estimated, against the
	// pending block of a running node
	for i, n := range nodes {
		var gas hexutil.Uint64
		require.NoError(t, n.client.Call(&gas, "eth_estimateGas", map[string]interface{}{
			"from": nodes[0].address, "to": common.HexToAddress("0x00000000000000000000000000000000000000bb"), "value": "0x1",
		}), "estimate on node %d", i)
		require.Equal(t, hexutil.Uint64(21000), gas, "estimate on node %d", i)
	}

	// Transactions which fail are included too, and every node agrees on what
	// they used: a creation which reverts, and one which runs out of gas
	const gasLimit = 100000
	for _, failing := range []struct {
		code      string
		usesItAll bool
	}{
		{"0x60006000fd", false}, // PUSH1 0 PUSH1 0 REVERT
		{"0x5b600056", true},    // JUMPDEST PUSH1 0 JUMP
	} {
		receipt := sendAndWaitStatus(t, nodes, 1, map[string]interface{}{
			"from": nodes[1].address, "data": failing.code, "gas": hexutil.Uint64(gasLimit), "gasPrice": "0x3b9aca00",
		}, 0)
		require.Equal(t, failing.usesItAll, receipt.GasUsed == gasLimit, "%s used %d", failing.code, receipt.GasUsed)
	}

	// The chain keeps going and every node agrees on it
	sendAndWait(t, nodes, 2, map[string]interface{}{
		"from": nodes[2].address, "to": recipient, "value": "0x1", "gas": "0x5208", "gasPrice": "0x3b9aca00",
	})
	height, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, nodes, height+2)
	var first string
	for i, n := range nodes {
		var block struct{ Hash, StateRoot string }
		require.NoError(t, n.client.Call(&block, "eth_getBlockByNumber", hexutil.Uint64(height), false))
		if i == 0 {
			first = block.Hash
		}
		require.Equal(t, first, block.Hash, "block %d on node %d", height, i)
	}

	// the snapshot nodes did build their snapshot, so the above used it
	for i, n := range nodes {
		if usesSnapshot(i) {
			output, err := ioutil.ReadFile(filepath.Join(n.dir, "geth.log"))
			require.NoError(t, err)
			require.Contains(t, string(output), "Generated state snapshot", "node %d", i)
		}
	}
}

type txReceipt struct {
	Status          hexutil.Uint64  `json:"status"`
	BlockNumber     *hexutil.Big    `json:"blockNumber"`
	ContractAddress *common.Address `json:"contractAddress"`
	GasUsed         hexutil.Uint64  `json:"gasUsed"`
}

// sendAndWait submits a transaction and waits until every node has included it.
func sendAndWait(t *testing.T, nodes []*node, from int, args map[string]interface{}) txReceipt {
	t.Helper()
	return sendAndWaitStatus(t, nodes, from, args, 1)
}

// sendAndWaitStatus is sendAndWait for a transaction which ends with the given
// status. All nodes have to report the same gas used.
func sendAndWaitStatus(t *testing.T, nodes []*node, from int, args map[string]interface{}, status uint64) txReceipt {
	t.Helper()
	var hash common.Hash
	eventually(t, 60*time.Second, "transaction submission", func() error {
		return nodes[from].client.Call(&hash, "eth_sendTransaction", args)
	})
	var receipt txReceipt
	var used hexutil.Uint64
	for i, n := range nodes {
		n := n
		eventually(t, 60*time.Second, fmt.Sprintf("receipt of %s on node %d", hash.Hex(), i), func() error {
			var r *txReceipt
			if err := n.client.Call(&r, "eth_getTransactionReceipt", hash); err != nil {
				return err
			}
			if r == nil || r.BlockNumber == nil {
				return fmt.Errorf("not mined yet")
			}
			receipt = *r
			return nil
		})
		require.Equal(t, hexutil.Uint64(status), receipt.Status, "status on node %d", i)
		if i == 0 {
			used = receipt.GasUsed
		}
		require.Equal(t, used, receipt.GasUsed, "gas used on node %d", i)
	}
	return receipt
}

func blockNumber(client *rpc.Client) (uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var number hexutil.Uint64
	err := client.CallContext(ctx, &number, "eth_blockNumber")
	return uint64(number), err
}

func waitForBlock(t *testing.T, nodes []*node, height uint64) {
	t.Helper()
	waitForBlockWithin(t, nodes, height, 90*time.Second)
}

// waitForBlockWithin is waitForBlock with the time of the caller: a chain which runs with a validator down loses a round on every block of
// that validator, so it needs more than the 90 seconds of the helper for 70 blocks.
func waitForBlockWithin(t *testing.T, nodes []*node, height uint64, timeout time.Duration) {
	t.Helper()
	for i, n := range nodes {
		n := n
		eventually(t, timeout, fmt.Sprintf("block %d on node %d", height, i), func() error {
			number, err := blockNumber(n.client)
			if err == nil && number < height {
				err = fmt.Errorf("at block %d", number)
			}
			return err
		})
	}
}

func eventually(t *testing.T, timeout time.Duration, what string, f func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %v", what, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func writeBlackboxConfig(t *testing.T, nodes []*node, i int) {
	n := nodes[i]
	var peers []map[string]string
	for j, other := range nodes {
		if i != j {
			peers = append(peers, map[string]string{"url": fmt.Sprintf("http://127.0.0.1:%d", other.bbPort)})
		}
	}
	writeJSON(t, filepath.Join(n.dir, "bb.json"), map[string]interface{}{
		"server":   map[string]interface{}{"port": n.bbPort, "hostaddr": "127.0.0.1"},
		"hostName": "http://127.0.0.1",
		"peer":     peers,
		"keys": map[string]interface{}{
			"passwords": []string{},
			"keyData": []map[string]string{
				{"config": filepath.Join(n.dir, "key.key"), "publicKey": filepath.Join(n.dir, "key.pub")},
			},
		},
		"socket":      filepath.Join(n.dir, "bb.ipc"),
		"dbfile":      filepath.Join(n.dir, "bb.db"),
		"peersdbfile": filepath.Join(n.dir, "bb-peers.db"),
	})
}

func writeGenesis(t *testing.T, dir string, nodes []*node) string {
	// The validators of the delegated proof of stake contract (Autonity 0.12.0): the node key
	// is the validator, the account of the node is its treasury.
	var validators []map[string]interface{}
	alloc := map[string]interface{}{}
	for _, n := range nodes {
		// the enode has the endpoint of the consensus network (acn) too
		url := enode.AppendConsensusEndpoint("127.0.0.1", fmt.Sprint(n.acnPort),
			enode.NewV4(&n.key.PublicKey, net.ParseIP("127.0.0.1"), n.p2pPort, n.p2pPort).URLv4())
		validators = append(validators, map[string]interface{}{
			"enode": url, "treasury": n.address.Hex(), "bondedStake": 100, "oracleAddress": n.address.Hex(),
			"consensusKey": hexutil.Encode(n.blsKey.PublicKey().Marshal()),
		})
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0, "istanbulBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": true,
			"tendermint": map[string]interface{}{},
			"autonityContract": map[string]interface{}{
				"validators": validators, "minBaseFee": 0, "blockPeriod": 1,
				"epochPeriod": 30, "unbondingPeriod": 60, "maxCommitteeSize": 21,
			},
		},
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}

// genesisIsTendermint tells whether the genesis file is of a Tendermint chain.
func genesisIsTendermint(t *testing.T, genesis string) bool {
	data, err := ioutil.ReadFile(genesis)
	require.NoError(t, err)
	var parsed struct {
		Config struct {
			Tendermint *json.RawMessage `json:"tendermint"`
			ZBFT       *json.RawMessage `json:"zbft"`
		} `json:"config"`
	}
	require.NoError(t, json.Unmarshal(data, &parsed))
	// ZBFT has the consensus network (ACN) and the keys file of Tendermint
	return parsed.Config.Tendermint != nil || parsed.Config.ZBFT != nil
}

func writeJSON(t *testing.T, path string, value interface{}) {
	data, err := json.MarshalIndent(value, "", "  ")
	require.NoError(t, err)
	require.NoError(t, ioutil.WriteFile(path, data, 0600))
}

// freePorts returns n ports which are free now. They are below the range the
// system picks from: a port out of that range can be taken by an outgoing
// connection again before geth binds it, which failed a run.
func freePorts(t *testing.T, n int) []int {
	random := rand.New(rand.NewSource(time.Now().UnixNano()))
	var ports []int
	for tries := 0; len(ports) < n; tries++ {
		require.Less(t, tries, 1000, "no free ports")
		port := 20000 + random.Intn(10000)
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		// held until all are chosen, so that none is chosen twice
		defer l.Close()
		ports = append(ports, port)
	}
	return ports
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s %v\n%s", name, args, out)
}

// start runs a long lived process logging to dir/logName, and returns its killer.
func start(t *testing.T, dir, logName string, env []string, name string, args ...string) func() {
	stop, _ := startCmd(t, dir, logName, env, name, args...)
	return stop
}

// startCmd is start, and a second function which asks the process to end (SIGINT) and waits for it: a geth which ends so writes its state
// (one which is killed starts again from the last block with a state on disk, as after a power loss).
func startCmd(t *testing.T, dir, logName string, env []string, name string, args ...string) (stop, interrupt func()) {
	log, err := os.Create(filepath.Join(dir, logName))
	require.NoError(t, err)
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	done := make(chan struct{})
	var once sync.Once
	reap := func() { once.Do(func() { _ = cmd.Wait(); _ = log.Close(); close(done) }) }
	stop = func() {
		_ = cmd.Process.Kill()
		reap()
	}
	interrupt = func() {
		_ = cmd.Process.Signal(os.Interrupt)
		waited := make(chan struct{})
		go func() { reap(); close(waited) }()
		select {
		case <-waited:
		case <-time.After(60 * time.Second):
			stop()
		}
	}
	return stop, interrupt
}
