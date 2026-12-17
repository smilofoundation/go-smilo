//go:build linux
// +build linux

package e2e

import (
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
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

	smiloutils "go-smilo/src/blockchain/smilobft/cmd/smiloutils/src"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// Real proofs through running nodes (task 9 of #252, docs/zbft-stage-b.md): the five anonymous operations with Groth16 proofs which the
// wallet of the circuit module makes (a program of its own: the circuit module needs gnark, which the node does not have) and the nodes
// verify in their blocks. The keys of the circuits are test keys from one party (`devkeys`), never a chain with value.
//
// The chain: four validators, seven genesis seats (four with the key of the term 0 of a node, three with no key), terms of 240 blocks. A
// seat registers any key (a seat and a key are not tied together), so five seats register the five keys of the term 1: the next keys of
// the four nodes, and a fifth of no node (five of the seven live seats pass the two thirds rule; four of five is a quorum, so the chain
// goes on with one member silent). Keyed seat 3 does not register: when the verdict list of the term 0 is out it exits with its reward,
// bonds, and unshields.
const (
	liveTermLength  = 240
	liveSettle      = 20
	liveGasPrice    = 1_000_000_000 // 1 gwei: a transaction below the tip of a proposer is not taken by the others
	liveRelayFee    = 1000
	liveKeyedSeats  = 4
	liveGenesisSeat = 7
)

// liveTools are the programs of the circuit module and the test keys.
type liveTools struct {
	dir    string // the directory of the files of the test
	wallet string // the binary stagebwallet
	keys   string // <circuit>.pk and <circuit>.nodevk
	count  int
}

var (
	sharedToolsOnce sync.Once
	sharedTools     *liveTools // the programs and the test keys, made once for the test process
	sharedToolsErr  error
)

// TestMain removes the shared tools (the proving keys are large) when the tests of the package are done.
func TestMain(m *testing.M) {
	code := m.Run()
	if sharedTools != nil {
		os.RemoveAll(sharedTools.dir)
	}
	os.Exit(code)
}

// makeSharedTools builds the programs of the circuit module and makes the test keys (one party: never for a chain with value).
func makeSharedTools() (*liveTools, error) {
	_, file, _, _ := runtime.Caller(0)
	root, err := filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", ".."))
	if err != nil {
		return nil, err
	}
	module := filepath.Join(root, "src", "blockchain", "smilobft", "consensus", "zbft", "stageb", "circuit")
	dir, err := os.MkdirTemp("", "sbl")
	if err != nil {
		return nil, err
	}
	tl := &liveTools{dir: dir, wallet: filepath.Join(dir, "stagebwallet"), keys: filepath.Join(dir, "keys")}
	if err := os.MkdirAll(tl.keys, 0o700); err != nil {
		return tl, err
	}
	for name, bin := range map[string]string{"./cmd/stagebwallet": tl.wallet, "./cmd/devkeys": filepath.Join(dir, "devkeys")} {
		cmd := exec.Command("go", "build", "-o", bin, name)
		cmd.Dir = module
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
		if out, err := cmd.CombinedOutput(); err != nil {
			return tl, fmt.Errorf("go build %s in the circuit module (it needs its own dependencies): %v\n%s", name, err, out)
		}
	}
	if out, err := exec.Command(filepath.Join(dir, "devkeys"), tl.keys).CombinedOutput(); err != nil {
		return tl, fmt.Errorf("devkeys: %v\n%s", err, out)
	}
	return tl, nil
}

// buildLiveTools gives a test its own directory for its files and the programs and keys all the tests share.
func buildLiveTools(t *testing.T) *liveTools {
	t.Helper()
	if os.Getenv("TEST_MODE") != "blackbox" {
		t.Skip("set TEST_MODE=blackbox to run")
	}
	sharedToolsOnce.Do(func() { sharedTools, sharedToolsErr = makeSharedTools() })
	require.NoError(t, sharedToolsErr)
	dir, err := os.MkdirTemp("", "sbl-test")
	require.NoError(t, err)
	t.Cleanup(func() {
		if !t.Failed() {
			os.RemoveAll(dir)
		}
	})
	return &liveTools{dir: dir, wallet: sharedTools.wallet, keys: sharedTools.keys}
}

// path is a new file name in the directory of the test (the tools never write over a file).
func (tl *liveTools) path(name string) string {
	tl.count++
	return filepath.Join(tl.dir, fmt.Sprintf("%03d-%s", tl.count, name))
}

func (tl *liveTools) runWallet(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(tl.wallet, args...).CombinedOutput()
	require.NoError(t, err, "stagebwallet %s\n%s", strings.Join(args, " "), out)
	return string(out)
}

// keyBlob is the verifying key of a circuit as the genesis holds it.
func (tl *liveTools) keyBlob(t *testing.T, name string) hexutil.Bytes {
	raw, err := os.ReadFile(filepath.Join(tl.keys, name+".nodevk"))
	require.NoError(t, err)
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return b
}

func stageBKeyFileOf(t *testing.T, seal *ecdsa.PrivateKey, bls blst.SecretKey) *smiloutils.StageBKeyFile {
	t.Helper()
	k := &smiloutils.StageBKeyFile{Seal: crypto.PubkeyToAddress(seal.PublicKey), SealKey: crypto.FromECDSA(seal), BLS: bls.PublicKey().Marshal(), BLSKey: bls.Marshal()}
	kh, err := stageb.KeyHash(k.Seal, k.BLS)
	require.NoError(t, err)
	k.KeyHash = common.Hash(kh.Bytes())
	return k
}

func (tl *liveTools) writeKey(t *testing.T, name string, k *smiloutils.StageBKeyFile) string {
	p := tl.path(name)
	raw, err := json.Marshal(k)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, raw, 0o600))
	return p
}

// liveSeat is a genesis seat: the note file of the wallet.
type liveSeat struct {
	note   string
	commit common.Hash
}

type liveNode struct {
	termNode
	later map[uint64]*smiloutils.StageBKeyFile // the keys of the terms 2 and 3 (they are in the keys file of the node too)
	next  *smiloutils.StageBKeyFile            // the key of the term 1
	seat  liveSeat
	key0  *smiloutils.StageBKeyFile
}

type liveChain struct {
	nw     *network
	nodes  []liveNode
	spares []liveSeat // the seats with no key
	fifth  *smiloutils.StageBKeyFile
	// fifthLater are the keys of the terms 2 and 3 of the key of no node which registers every term (the fifth)
	fifthLater map[uint64]*smiloutils.StageBKeyFile
	extra      []*smiloutils.StageBKeyFile // two more keys of no node (the keys of the term 2 of a seat which registers again, or of the term 4)
	genesis    string
	senders    []*ecdsa.PrivateKey // accounts of the genesis which are no node's: the transactions of a test which must not share a nonce with the reports
}

// sender returns the i-th account which is no node's, imported and unlocked on the node `via`; the account is a node value whose client is
// that of `via`, so the helpers of the tests (submit, nonceOf, balanceAt) take it as they take a node.
func (lc *liveChain) sender(t *testing.T, i int, via *node) *node {
	t.Helper()
	key := lc.senders[i]
	hexKey := hex.EncodeToString(crypto.FromECDSA(key))
	var addr common.Address
	require.NoError(t, via.client.Call(&addr, "personal_importRawKey", hexKey, keyPassword))
	var ok bool
	require.NoError(t, via.client.Call(&ok, "personal_unlockAccount", addr, keyPassword, 0))
	require.True(t, ok)
	return &node{client: via.client, address: addr, rpcPort: via.rpcPort}
}

// A liveOption changes the network before it starts (the config of the chain, or how a node runs).
type liveOption func(nw *network, z *params.ZBFTConfig, b *params.ZBFTStageB)

// withSilentBps sets the penalty of a silent key (basis points of a seat), with the least sample the config needs for it.
func withSilentBps(bps uint64) liveOption {
	return func(_ *network, z *params.ZBFTConfig, _ *params.ZBFTStageB) {
		z.SilentBps = bps
	}
}

// withReportReward sets what the reporter of an equivocation is paid from the pool of the term of the guilty key.
func withReportReward(wei int64) liveOption {
	return func(_ *network, _ *params.ZBFTConfig, b *params.ZBFTStageB) { b.ReportReward = big.NewInt(wei) }
}

// withByzantineNode runs node i with a geth built with the tag faulty: from the block `from` it signs two prevotes of a round.
// A test which uses it must not call restartAllGeth (it starts every node with the honest geth): stop and start the nodes with
// network.stopNode and startNode.
func withByzantineNode(i int, from uint64) liveOption { return withByzantineMode(i, "prevote", from) }

// withByzantineMode is withByzantineNode with the fault named: "prevote" (two prevotes of a round: an equivocation) or "prevote-unknown"
// (a prevote for a value no proposal was made for: the rule PVN of the paper, which the key can not justify when it is accused).
func withByzantineMode(i int, mode string, from uint64) liveOption {
	return func(nw *network, _ *params.ZBFTConfig, _ *params.ZBFTStageB) {
		faulty := filepath.Join(nw.dir, "geth-faulty")
		cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
		cmd.Dir = nw.root
		out, err := cmd.CombinedOutput()
		require.NoError(nw.t, err, string(out))
		nw.nodeGeth = func(n int) string {
			if n == i {
				return faulty
			}
			return ""
		}
		nw.nodeEnv = func(n int) []string {
			if n == i {
				return []string{"ZBFT_BYZANTINE=" + mode, fmt.Sprintf("ZBFT_BYZANTINE_FROM=%d", from)}
			}
			return nil
		}
	}
}

func startLiveStageBNetwork(t *testing.T, tl *liveTools, opts ...liveOption) *liveChain {
	nw := newNetwork(t)
	// RewardShareBps 10000: the whole fee of a block goes to the pool of the term and none to the account of the node which proposes it, so the
	// balance of a sender changes by what it pays and what an operation pays it, and nothing else (the assertions of the balances rely on it)
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: zbftEpochPeriod, Transport: "engine", TermLength: liveTermLength, TermFreeze: 60,
		UnbondingPeriod: zbftUnbondingPeriod, SeatSize: big.NewInt(seatSize), RewardShareBps: 10000, MinSample: 8}
	b := &params.ZBFTStageB{RelayFee: big.NewInt(liveRelayFee), SeatFloorBps: 8000, RegMargin: 10, SettleBlocks: liveSettle}
	b.Keys = params.ZBFTStageBKeys{Register: tl.keyBlob(t, "register"), Deposit: tl.keyBlob(t, "deposit"), Exit: tl.keyBlob(t, "exit"),
		Bond: tl.keyBlob(t, "bond"), Unshield: tl.keyBlob(t, "unshield")}
	lc := &liveChain{nw: nw, nodes: make([]liveNode, len(nw.nodes))}
	alloc := map[string]interface{}{}
	chain := big.NewInt(chainID)
	seat := func(keyFile string) liveSeat {
		note, commitFile := tl.path("seat.json"), tl.path("commit.txt")
		args := []string{"genesis-seat", "-seat-size", fmt.Sprint(int64(seatSize)), "-note-out", note, "-out", commitFile}
		if keyFile == "" {
			args = append(args, "-no-key")
		} else {
			args = append(args, "-key", keyFile)
		}
		tl.runWallet(t, args...)
		raw, err := os.ReadFile(commitFile)
		require.NoError(t, err)
		return liveSeat{note: note, commit: common.HexToHash(strings.TrimSpace(string(raw)))}
	}
	for i, n := range nw.nodes {
		seal, err := crypto.GenerateKey()
		require.NoError(t, err)
		keyFile := filepath.Join(nw.dir, fmt.Sprintf("seal%d", i))
		require.NoError(t, crypto.SaveECDSA(keyFile, seal))
		nextSeal, err := crypto.GenerateKey()
		require.NoError(t, err)
		nextBLS, err := blst.RandKey()
		require.NoError(t, err)
		keysFile := filepath.Join(nw.dir, fmt.Sprintf("keys%d.json", i))
		entries := []map[string]interface{}{{
			"term": 1, "seal": hexutil.Encode(crypto.FromECDSA(nextSeal)), "bls": hexutil.Encode(nextBLS.Marshal()),
		}}
		// the keys of the terms 2 and 3 are in the file too: a node takes the key of a term when the term starts (they are registered only
		// by the tests which run that far)
		later := map[uint64]*smiloutils.StageBKeyFile{}
		for term := uint64(2); term <= 3; term++ {
			lSeal, err := crypto.GenerateKey()
			require.NoError(t, err)
			lBLS, err := blst.RandKey()
			require.NoError(t, err)
			entries = append(entries, map[string]interface{}{"term": term, "seal": hexutil.Encode(crypto.FromECDSA(lSeal)), "bls": hexutil.Encode(lBLS.Marshal())})
			later[term] = stageBKeyFileOf(t, lSeal, lBLS)
		}
		writeJSON(t, keysFile, entries)
		ln := &lc.nodes[i]
		ln.later = later
		ln.termNode = termNode{seal: seal, keyFile: keyFile, keysFile: keysFile, nextSeal: nextSeal, nextBLS: nextBLS}
		ln.key0 = stageBKeyFileOf(t, seal, n.blsKey)
		ln.next = stageBKeyFileOf(t, nextSeal, nextBLS)
		ln.seat = seat(tl.writeKey(t, "key0.json", ln.key0))
		entry, err := ln.key0.GenesisNote(chain, ln.seat.commit)
		require.NoError(t, err)
		b.Notes = append(b.Notes, *entry)
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	for i := liveKeyedSeats; i < liveGenesisSeat; i++ {
		s := seat("")
		lc.spares = append(lc.spares, s)
		b.Notes = append(b.Notes, params.ZBFTStageBNote{Commit: s.commit.Bytes()})
	}
	fifthSeal, err := crypto.GenerateKey()
	require.NoError(t, err)
	fifthBLS, err := blst.RandKey()
	require.NoError(t, err)
	lc.fifth = stageBKeyFileOf(t, fifthSeal, fifthBLS)
	lc.fifthLater = map[uint64]*smiloutils.StageBKeyFile{}
	for term := uint64(2); term <= 3; term++ {
		seal, err := crypto.GenerateKey()
		require.NoError(t, err)
		bls, err := blst.RandKey()
		require.NoError(t, err)
		lc.fifthLater[term] = stageBKeyFileOf(t, seal, bls)
	}
	for i := 0; i < 2; i++ {
		seal, err := crypto.GenerateKey()
		require.NoError(t, err)
		bls, err := blst.RandKey()
		require.NoError(t, err)
		lc.extra = append(lc.extra, stageBKeyFileOf(t, seal, bls))
	}
	for i := 0; i < 2; i++ {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		lc.senders = append(lc.senders, key)
		alloc[crypto.PubkeyToAddress(key.PublicKey).Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	for _, opt := range opts {
		opt(nw, z, b)
	}

	z.StageB = b
	require.NoError(t, z.Check())
	raw, err := json.Marshal(z)
	require.NoError(t, err)
	var zbftConfig map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &zbftConfig))
	lc.genesis = filepath.Join(nw.dir, "genesis.json")
	writeJSON(t, lc.genesis, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": false,
			"zbft": zbftConfig,
		},
		"difficulty": "0x1", "gasLimit": "0x20000000", "alloc": alloc,
	})
	nw.nodeArgs = func(i int, n *node) []string {
		return []string{"--zbft.sealkey", lc.nodes[i].keyFile, "--zbft.keys", lc.nodes[i].keysFile}
	}
	nw.startValidators(lc.genesis, "eth,net,web3,personal,zbft,zbftadmin,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		}
	}
	return lc
}

// stageBNow is the part of zbft_getStageB the test looks at.
type stageBNow struct {
	Number       hexutil.Uint64            `json:"blockNumber"`
	NoteCount    hexutil.Uint64            `json:"noteCount"`
	Live         hexutil.Uint64            `json:"live"`
	JudgedCount  hexutil.Uint64            `json:"judgedCount"`
	Shielded     *hexutil.Big              `json:"shielded"`
	Term         hexutil.Uint64            `json:"term"`
	NewNotesOpen bool                      `json:"newNotesOpen"`
	Gas          map[string]hexutil.Uint64 `json:"gas"`
	Registration struct {
		Term       hexutil.Uint64 `json:"term"`
		Open       bool           `json:"open"`
		CloseBlock hexutil.Uint64 `json:"closeBlock"`
	} `json:"registration"`
	Rules *struct {
		Bonds      *hexutil.Big `json:"bonds"`
		ReportBond *hexutil.Big `json:"reportBond"`
	} `json:"rules"` // only on a chain which enforces the rules of the paper
}

func stageBOf(t *testing.T, n *node, at interface{}) stageBNow {
	t.Helper()
	var s stageBNow
	if at == nil {
		require.NoError(t, n.client.Call(&s, "zbft_getStageB"))
	} else {
		require.NoError(t, n.client.Call(&s, "zbft_getStageB", at))
	}
	return s
}

func rpcURL(n *node) string { return fmt.Sprintf("http://127.0.0.1:%d", n.rpcPort) }

type liveReceipt struct {
	Status      hexutil.Uint64 `json:"status"`
	BlockNumber *hexutil.Big   `json:"blockNumber"`
	GasUsed     hexutil.Uint64 `json:"gasUsed"`
	Logs        []struct {
		Address common.Address `json:"address"`
		Topics  []common.Hash  `json:"topics"`
		Data    hexutil.Bytes  `json:"data"`
	} `json:"logs"`
}

var stageBLeafTopic = common.HexToHash("0xe5da40c4b13b103f0d3b41656cc49c4c65437f8837275cb708f2946416290771")

// leavesOf are the commitments of the leaf logs of a receipt, in the order of the tree.
func (r *liveReceipt) leavesOf(t *testing.T) []common.Hash {
	var out []common.Hash
	for _, l := range r.Logs {
		if len(l.Topics) > 0 && l.Topics[0] == stageBLeafTopic {
			require.Equal(t, params.ZBFTStakingAddress, l.Address)
			out = append(out, common.BytesToHash(l.Data))
		}
	}
	return out
}

func submit(t *testing.T, from *node, nonce uint64, value *big.Int, gas hexutil.Uint64, data []byte) (common.Hash, error) {
	var hash common.Hash
	err := from.client.Call(&hash, "eth_sendTransaction", map[string]interface{}{
		"from": from.address, "to": params.ZBFTStakingAddress, "value": hexutil.EncodeBig(value), "data": hexutil.Encode(data),
		"gas": hexutil.EncodeUint64(uint64(gas)), "gasPrice": hexutil.EncodeUint64(liveGasPrice), "nonce": hexutil.EncodeUint64(nonce),
	})
	return hash, err
}

// mined waits for the receipt on every node (the same block, the same status, the same gas).
func mined(t *testing.T, nodes []*node, hash common.Hash, status uint64) *liveReceipt {
	t.Helper()
	var first *liveReceipt
	for i, n := range nodes {
		var r *liveReceipt
		eventually(t, 3*time.Minute, fmt.Sprintf("receipt %s on node %d", hash.Hex(), i), func() error {
			r = nil
			if err := n.client.Call(&r, "eth_getTransactionReceipt", hash); err != nil {
				return err
			}
			if r == nil || r.BlockNumber == nil {
				return fmt.Errorf("not mined yet")
			}
			return nil
		})
		require.Equal(t, hexutil.Uint64(status), r.Status, "status on node %d", i)
		if first == nil {
			first = r
		}
		require.Equal(t, first.BlockNumber.ToInt(), r.BlockNumber.ToInt(), "the block on node %d", i)
		require.Equal(t, first.GasUsed, r.GasUsed, "gas used on node %d", i)
		require.Equal(t, first.leavesOf(t), r.leavesOf(t), "leaves on node %d", i)
	}
	return first
}

func balanceAt(t *testing.T, n *node, a common.Address, block uint64) *big.Int {
	t.Helper()
	var b hexutil.Big
	require.NoError(t, n.client.Call(&b, "eth_getBalance", a, hexutil.EncodeUint64(block)))
	return b.ToInt()
}

// requireSameState: every node has the same block, so the same state root: each node ran every proof of the chain.
func requireSameState(t *testing.T, nodes []*node, height uint64) {
	t.Helper()
	waitForBlock(t, nodes, height)
	ref := headerAt(t, nodes[0], height)
	var refInfo string
	for i, n := range nodes {
		h := headerAt(t, n, height)
		require.Equal(t, ref.Hash(), h.Hash(), "node %d", i)
		require.Equal(t, ref.Root, h.Root, "node %d", i)
		raw, err := json.Marshal(stageBOf(t, n, hexutil.EncodeUint64(height)))
		require.NoError(t, err)
		if i == 0 {
			refInfo = string(raw)
		}
		require.JSONEq(t, refInfo, string(raw), "node %d answers as node 0 at the block %d", i, height)
	}
}

func TestZBFTStageBLiveProofs(t *testing.T) {
	tl := buildLiveTools(t)
	lc := startLiveStageBNetwork(t, tl)
	nw := lc.nw
	nodes := nw.nodes
	chain := big.NewInt(chainID)
	relayer, other := nodes[0], nodes[1]
	fee := big.NewInt(liveRelayFee)
	price := big.NewInt(liveGasPrice)

	fetch := func(from *node) string {
		out := tl.path("chain.json")
		tl.runWallet(t, "fetch", "-rpc", rpcURL(from), "-out", out)
		return out
	}
	nonceOf := func(n *node) uint64 {
		var c hexutil.Uint64
		require.NoError(t, n.client.Call(&c, "eth_getTransactionCount", n.address, "pending"))
		return uint64(c)
	}

	// ---- the term 0: the chain as the genesis made it
	waitForBlock(t, nodes, 4)
	info := stageBOf(t, nodes[0], nil)
	require.Equal(t, uint64(liveGenesisSeat), uint64(info.NoteCount))
	require.Equal(t, uint64(liveGenesisSeat), uint64(info.Live))
	require.Equal(t, uint64(0), uint64(info.Term))
	require.True(t, info.Registration.Open)
	closeBlock := uint64(info.Registration.CloseBlock)
	require.Equal(t, uint64(liveTermLength+1-60), closeBlock, "the term 1 starts at 241 and the registration closes 60 blocks before it: the block 181 is the first refused")
	gas := info.Gas
	require.NotZero(t, gas["register"])

	// ---- five registrations for the term 1, proven from one read of the chain (the ring of sealed roots keeps its root)
	chain0 := fetch(nodes[2])
	type reg struct {
		seat liveSeat
		key  *smiloutils.StageBKeyFile
		data []byte
	}
	regs := []reg{
		{seat: lc.nodes[0].seat, key: lc.nodes[0].next},
		{seat: lc.nodes[1].seat, key: lc.nodes[1].next},
		{seat: lc.nodes[2].seat, key: lc.nodes[2].next},
		{seat: lc.spares[0], key: lc.nodes[3].next}, // a seat with no key registers the key of node 3
		{seat: lc.spares[1], key: lc.fifth},         // and another the key of no node
	}
	prepare := func(seat liveSeat, key *smiloutils.StageBKeyFile, sender *node) []byte {
		keyFile := tl.writeKey(t, "next.json", key)
		prepared := tl.path("prepared.json")
		tl.runWallet(t, "register", "-chain", chain0, "-keys", tl.keys, "-note", seat.note, "-key", keyFile, "-term", "1",
			"-relayer", sender.address.Hex(), "-note-out", tl.path("seat-new.json"), "-out", prepared)
		var prep smiloutils.PreparedRegister
		raw, err := os.ReadFile(prepared)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &prep))
		data, err := smiloutils.RegisterCalldata(key, chain, &prep)
		require.NoError(t, err)
		return data
	}
	for i := range regs {
		regs[i].data = prepare(regs[i].seat, regs[i].key, relayer)
	}
	// the sixth proof, which the chain refuses once the key of the node 0 is registered, is made here with the five (from the same read, inside the window)
	reused := prepare(lc.spares[2], lc.nodes[0].next, relayer)

	// refused, before the transaction of the holder is mined (the nullifier is not spent yet): a proof of the relayer 0 sent by the sender 1
	// (the relayer is in the proof and in the proofs of possession of the key), and a proof with a byte changed
	noteCount := stageBOf(t, nodes[0], nil).NoteCount
	_, err := submit(t, other, nonceOf(other), big.NewInt(0), gas["register"], regs[0].data)
	require.Error(t, err, "the registration of the relayer 0 from another sender")
	require.Contains(t, err.Error(), "the proof does not verify", "the relayer is a public input of the proof")
	require.Contains(t, err.Error(), "anonymous operation")
	forged := append([]byte{}, regs[0].data...)
	forged[len(forged)-1] ^= 1
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["register"], forged)
	require.Error(t, err, "a proof with a changed byte")
	require.Contains(t, err.Error(), "malformed anonymous operation", "a point which is not on the curve does not decode: the peer which relays it is dropped")

	before := balanceAt(t, nodes[0], relayer.address, mustBlock(t, nodes[0]))
	var last, gasUsed uint64
	sendRegs := func(idx ...int) {
		nonce := nonceOf(relayer)
		var hashes []common.Hash
		for k, i := range idx {
			h, err := submit(t, relayer, nonce+uint64(k), big.NewInt(0), gas["register"], regs[i].data)
			require.NoError(t, err, "registration %d", i)
			hashes = append(hashes, h)
		}
		for k, h := range hashes {
			i := idx[k]
			rec := mined(t, nodes, h, 1)
			require.Len(t, rec.leavesOf(t), 1, "registration %d appends one leaf", i)
			require.Equal(t, common.BytesToHash(regs[i].data[33:65]), rec.leavesOf(t)[0], "the leaf of registration %d is the new commitment the wallet made", i)
			gasUsed += uint64(rec.GasUsed)
			if n := rec.BlockNumber.ToInt().Uint64(); n > last {
				last = n
			}
		}
	}
	sendRegs(0, 1, 2)

	// ---- no quorum, and back: with two of the four validators stopped there are two of the three the quorum needs, so no block is made;
	// when they are back the chain goes on
	lc.nw.stopNode(2)
	lc.nw.stopNode(3)
	stalled := mustBlock(t, nodes[0])
	time.Sleep(15 * time.Second)
	require.LessOrEqual(t, mustBlock(t, nodes[0]), stalled+1, "two of four validators are no quorum: the chain does not make blocks")
	lc.nw.startNode(2, nodes[:2])
	lc.nw.startNode(3, nodes[:3])
	waitForBlockWithin(t, nodes, stalled+8, 5*time.Minute)

	// ---- every validator restarted, with notes in the tree: the state, the nullifiers and the ring of roots are on disk
	atRestart := mustBlock(t, nodes[0])
	requireSameState(t, nodes, atRestart)
	preRestart := stageBOf(t, nodes[0], hexutil.EncodeUint64(atRestart))
	require.Equal(t, uint64(liveGenesisSeat+3), uint64(preRestart.NoteCount))
	restartAllGeth(t, lc.nw, lc.genesis)
	waitForBlockWithin(t, nodes, atRestart+5, 5*time.Minute)
	requireSameState(t, nodes, atRestart)
	postRestart := stageBOf(t, nodes[0], hexutil.EncodeUint64(atRestart))
	require.Equal(t, preRestart, postRestart, "the stage B state of the block is the same after the restart")
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["register"], regs[0].data)
	require.Error(t, err, "a registration of before the restart")
	require.Contains(t, err.Error(), "the nullifier is spent", "the set of nullifiers is on disk")
	// the two proofs which were made before the restart still hold: their root is in the ring, which is on disk too
	sendRegs(3, 4)
	require.Less(t, last, closeBlock, "the registrations are in the window")
	// the relayer paid the gas at 1 gwei and got the relay fee of each, out of the notes: the numbers of the node and of the wallet agree
	// (the balance of the block of the last one, nothing else of the relayer is in these blocks)
	after := balanceAt(t, nodes[0], relayer.address, last)
	want := new(big.Int).Sub(new(big.Int).Mul(big.NewInt(int64(len(regs))), fee), new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), price))
	require.Equal(t, want, new(big.Int).Sub(after, before), "the relayer: five relay fees less the gas")
	require.Equal(t, uint64(noteCount)+uint64(len(regs)), uint64(stageBOf(t, nodes[0], hexutil.EncodeUint64(last)).NoteCount))

	// refused after: the same registration again (its nullifier is spent), and a seal key which the chain has seen (a new seat, the key of
	// the node 0 which the first registration made known)
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["register"], regs[0].data)
	require.Error(t, err, "the same registration again")
	require.Contains(t, err.Error(), "the nullifier is spent")
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["register"], reused)
	require.Error(t, err, "a key the chain has seen")
	require.Contains(t, err.Error(), "the seal address was registered before")

	// ---- the decision at the end of the block 180: five keys of seven seats, no fork
	waitForBlockWithin(t, nodes, closeBlock+1, 8*time.Minute)
	for i, n := range nodes {
		var rot rotationInfo
		require.NoError(t, n.client.Call(&rot, "zbft_getRotation", 1), "node %d", i)
		require.Equal(t, rotationInfo{State: "accepted", Keys: 5, Named: 0}, rot, "node %d: the keys came from registrations", i)
	}

	// ---- the term 1 is made by the registered keys (the four of the nodes sign, the fifth is silent)
	waitForBlockWithin(t, nodes, liveTermLength+12, 8*time.Minute)
	newKeys := map[common.Address]bool{}
	for _, ln := range lc.nodes {
		newKeys[crypto.PubkeyToAddress(ln.nextSeal.PublicKey)] = true
	}
	signers := sealersOf(t, nodes[0], liveTermLength+1, liveTermLength+12)
	require.NotEmpty(t, signers)
	for s := range signers {
		require.True(t, newKeys[s], "a block of the term 1 is signed by %s, a key no registration named", s.Hex())
	}

	// ---- a deposit (public coin into a seat), in the term 1: the proof names the term of its block
	dep := stageBOf(t, nodes[0], nil)
	require.Equal(t, uint64(1), uint64(dep.Term))
	require.True(t, dep.NewNotesOpen)
	liveBefore := uint64(dep.Live)
	depositor := other
	chainT1 := fetch(nodes[3])
	deposit := func(nonce uint64) []byte {
		out := tl.path("deposit.hex")
		tl.runWallet(t, "deposit", "-chain", chainT1, "-keys", tl.keys, "-origin", depositor.address.Hex(), "-nonce", fmt.Sprint(nonce),
			"-note-out", tl.path("deposit-seat.json"), "-out", out)
		return readHex(t, out)
	}
	// a deposit has a public sender (it is no condition of validity of a transaction: only the four anonymous operations are): of half a seat
	// it is mined and reverted (status 0), takes no coin and appends no leaf, and costs the gas
	depNonce := nonceOf(depositor)
	balBefore := balanceAt(t, nodes[0], depositor.address, mustBlock(t, nodes[0]))
	h0, err := submit(t, depositor, depNonce, big.NewInt(seatSize/2), gas["deposit"], deposit(depNonce))
	require.NoError(t, err)
	bad := mined(t, nodes, h0, 0)
	require.Empty(t, bad.leavesOf(t), "a reverted deposit makes no note")
	bb := bad.BlockNumber.ToInt().Uint64()
	require.Equal(t, new(big.Int).Mul(new(big.Int).SetUint64(uint64(bad.GasUsed)), price), new(big.Int).Sub(balBefore, balanceAt(t, nodes[0], depositor.address, bb)),
		"the coin of a reverted deposit came back: it cost the gas only")
	require.Equal(t, liveBefore, uint64(stageBOf(t, nodes[0], hexutil.EncodeUint64(bb)).Live))
	depNonce++
	data := deposit(depNonce)
	h, err := submit(t, depositor, depNonce, big.NewInt(seatSize), gas["deposit"], data)
	require.NoError(t, err)
	rec := mined(t, nodes, h, 1)
	require.Equal(t, []common.Hash{common.BytesToHash(data[1:33])}, rec.leavesOf(t))
	after1 := stageBOf(t, nodes[0], hexutil.EncodeBig(rec.BlockNumber.ToInt()))
	require.Equal(t, liveBefore+1, uint64(after1.Live))

	// ---- the verdict list of the term 0 closes (the evidence window and the settlement), and then keyed seat 3, which never registered,
	// exits with its reward, bonds, and unshields
	for i, n := range nodes { // every node: the wallet reads one of them, and a node a block behind would give it a count of 0
		eventually(t, 4*time.Minute, fmt.Sprintf("the verdict list of the term 0 on node %d", i), func() error {
			if stageBOf(t, n, nil).JudgedCount < 1 {
				return fmt.Errorf("judged count 0")
			}
			return nil
		})
	}
	chainJ := fetch(nodes[1])
	exitNote, exitTx := tl.path("value.json"), tl.path("exit.hex")
	tl.runWallet(t, "exit", "-chain", chainJ, "-keys", tl.keys, "-note", lc.nodes[3].seat.note, "-relayer", relayer.address.Hex(), "-note-out", exitNote, "-out", exitTx)
	valueOf := func(file string) *big.Int {
		var nf struct{ Value *struct{ Value string } }
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &nf))
		v, ok := new(big.Int).SetString(nf.Value.Value, 10)
		require.True(t, ok)
		return v
	}
	seatBig := big.NewInt(seatSize)
	exitValue := valueOf(exitNote)
	require.Equal(t, 1, exitValue.Cmp(new(big.Int).Add(seatBig, fee)), "the exit value is the seat and its reward, less the fee: it holds a reward, so the value is above the seat and the fee and it can bond")
	live := uint64(stageBOf(t, nodes[0], nil).Live)

	balRelayer := func(block uint64) *big.Int { return balanceAt(t, nodes[0], relayer.address, block) }
	send := func(file string, leaves int, g hexutil.Uint64) *liveReceipt {
		d := readHex(t, file)
		h, err := submit(t, relayer, nonceOf(relayer), big.NewInt(0), g, d)
		require.NoError(t, err)
		r := mined(t, nodes, h, 1)
		require.Len(t, r.leavesOf(t), leaves)
		// the relayer is paid the relay fee, out of the note, and pays the gas
		b := r.BlockNumber.ToInt().Uint64()
		require.Equal(t, new(big.Int).Sub(fee, new(big.Int).Mul(new(big.Int).SetUint64(uint64(r.GasUsed)), price)),
			new(big.Int).Sub(balRelayer(b), balRelayer(b-1)), "the relayer at the block %d", b)
		return r
	}
	exitRec := send(exitTx, 1, gas["exit"])
	require.Equal(t, live-1, uint64(stageBOf(t, nodes[0], hexutil.EncodeBig(exitRec.BlockNumber.ToInt())).Live))

	chainE := fetch(nodes[2])
	seat2, change2, bondTx := tl.path("seat2.json"), tl.path("change2.json"), tl.path("bond.hex")
	tl.runWallet(t, "bond", "-chain", chainE, "-keys", tl.keys, "-note", exitNote, "-relayer", relayer.address.Hex(), "-note-out", seat2, "-change-out", change2, "-out", bondTx)
	bondRec := send(bondTx, 2, gas["bond"])
	require.Equal(t, live, uint64(stageBOf(t, nodes[0], hexutil.EncodeBig(bondRec.BlockNumber.ToInt())).Live))

	change := valueOf(change2)
	require.Equal(t, new(big.Int).Sub(exitValue, new(big.Int).Add(seatBig, fee)), change, "the change of the bond: the value less the seat and the fee")
	amount := new(big.Int).Div(new(big.Int).Sub(change, fee), big.NewInt(2))
	require.Equal(t, 1, amount.Sign())
	to := common.HexToAddress("0xfeedfacefeedfacefeedfacefeedfacefeedface")
	require.Zero(t, balanceAt(t, nodes[0], to, mustBlock(t, nodes[0])).Sign())
	chainB := fetch(nodes[3])
	rest, unTx := tl.path("rest.json"), tl.path("unshield.hex")
	tl.runWallet(t, "unshield", "-chain", chainB, "-keys", tl.keys, "-note", change2, "-amount", amount.String(), "-to", to.Hex(), "-relayer", relayer.address.Hex(), "-note-out", rest, "-out", unTx)
	unRec := send(unTx, 1, gas["unshield"])
	ub := unRec.BlockNumber.ToInt().Uint64()
	shieldedBefore := stageBOf(t, nodes[0], hexutil.EncodeUint64(ub-1)).Shielded.ToInt() // the block before: nothing else moves it in the block
	require.Equal(t, amount, balanceAt(t, nodes[0], to, ub), "the address got the amount")
	require.Equal(t, new(big.Int).Sub(shieldedBefore, new(big.Int).Add(amount, fee)), stageBOf(t, nodes[0], hexutil.EncodeUint64(ub)).Shielded.ToInt(),
		"the shielded coin went down by the amount and the fee")

	// the spent note cannot be spent again: the same exit and the same unshield are refused
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["unshield"], readHex(t, unTx))
	require.Error(t, err, "the unshield again")
	require.Contains(t, err.Error(), "the nullifier is spent")
	_, err = submit(t, relayer, nonceOf(relayer), big.NewInt(0), gas["exit"], readHex(t, exitTx))
	require.Error(t, err, "the exit again")
	require.Contains(t, err.Error(), "the nullifier is spent")

	// ---- every node ran every proof: the same chain, the same state, the same answers of the reader
	requireSameState(t, nodes, ub+3)

	// ---- a node which starts now and syncs the whole chain from the genesis runs every proof of it (registrations, a deposit, an exit, a
	// bond, an unshield, a rotation, the settlement) and gets the same blocks and the same state
	late := startRelayAPI(t, lc.nw, lc.genesis, "late", "eth,net,web3,admin,zbft")
	for _, n := range nodes {
		var added bool
		require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(n)))
	}
	requireSameState(t, append(append([]*node{}, nodes...), late), ub+3)
	require.Equal(t, amount, balanceAt(t, late, to, ub), "the node which synced has the unshield")
	chainEnd := fetch(nodes[3]) // the wallet's tree and the node's agree on the root (fetch refuses a root the node does not know)
	require.FileExists(t, chainEnd)
}

func mustBlock(t *testing.T, n *node) uint64 {
	t.Helper()
	b, err := blockNumber(n.client)
	require.NoError(t, err)
	return b
}

func readHex(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	b, err := hexutil.Decode(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return b
}
