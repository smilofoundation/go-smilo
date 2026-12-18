//go:build linux
// +build linux

package e2e

import (
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

const (
	zbftEpochPeriod     = 30
	zbftUnbondingPeriod = 10
	seatSize            = 1000000000000000000 // one coin
)

// startZBFT starts the validators of a ZBFT network on real processes: the committee is the one of the genesis, the consensus messages
// travel on the engine channel of the eth protocol, and the validators are eth peers of each other.
func startZBFT(t *testing.T) *network {
	return startZBFTWith(t, "")
}

// startZBFTWith starts the network with the transport key of the genesis: "" (left out) or "engine"; the engine channel is the only one.
func startZBFTWith(t *testing.T, transport string) *network {
	nw := newNetwork(t)
	nw.startValidators(writeZBFTGenesisWith(t, nw.dir, nw.nodes, transport), "eth,net,web3,personal,zbft,zbftadmin,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// The same network with the consensus messages on the engine channel of the eth protocol (no consensus network): the validators are
// eth peers of each other and the chain is the same on all.
func TestZBFTEngineTransport(t *testing.T) {
	nw := startZBFTWith(t, "engine")
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 40
	waitForBlock(t, nodes, blocks)
	checkZBFTChain(t, nodes, blocks)
	// the capability of the engine is the one of this transport
	var peers []struct {
		Caps []string `json:"caps"`
	}
	require.NoError(t, nodes[0].client.Call(&peers, "admin_peers"))
	require.NotEmpty(t, peers)
	for _, p := range peers {
		require.Contains(t, p.Caps, "zbft/1")
	}
}

// A ZBFT network of four validators produces blocks and processes public and private transactions; all nodes have the same
// chain, every block is proposed by a member of the committee, and the blocks have the ZBFT digest.
func TestZBFTNetwork(t *testing.T) {
	nw := startZBFT(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 40 // past the first epoch boundary (the epoch period of the genesis is 30)
	waitForBlock(t, nodes, blocks)
	checkZBFTChain(t, nodes, blocks)
}

// With one validator down (three of four are a quorum) the chain goes on. With two down the quorum is gone and the chain
// stops: it does not make a block without a quorum.
func TestZBFTLivenessAndSafety(t *testing.T) {
	nw := startZBFT(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	stopNode := func(i int) { nw.stops[len(nodes)+i]() } // after the blackbox processes, in the order of the nodes
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	waitForBlock(t, alive, head+5)

	stopNode(1)
	alive = nodes[2:]
	time.Sleep(5 * time.Second) // what was in flight
	frozen, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	time.Sleep(25 * time.Second)
	for i, n := range alive {
		number, err := blockNumber(n.client)
		require.NoError(t, err)
		require.LessOrEqual(t, number, frozen+1, "node %d made blocks without a quorum", i+2)
	}
}

// checkZBFTChain checks the blocks 1 to `blocks` of every node: the same hashes, the digest, the proposer is in the
// committee, and the epoch of the genesis and of the first epoch boundary.
func checkZBFTChain(t *testing.T, nodes []*node, blocks int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	committee := map[common.Address]bool{}
	for _, n := range nodes {
		committee[n.address] = true
	}
	var reference []common.Hash
	for i, n := range nodes {
		client := ethclient.NewClient(n.client)
		for number := int64(0); number <= blocks; number++ {
			header, err := client.HeaderByNumber(ctx, big.NewInt(number))
			require.NoError(t, err)
			if i == 0 {
				reference = append(reference, header.Hash())
			}
			require.Equal(t, reference[number], header.Hash(), "block %d of node %d", number, i)
			if i != 0 {
				continue
			}
			require.Equal(t, types.ZBFTDigest, header.MixDigest, "block %d", number)
			require.Equal(t, int64(1), header.Difficulty.Int64())
			if number == 0 {
				require.NotNil(t, header.Epoch, "the genesis block has the epoch")
				require.Equal(t, len(nodes), header.Epoch.Committee.Len())
				require.Equal(t, int64(len(nodes)), header.Epoch.Committee.TotalVotingPower().Int64(), "a seat each")
				continue
			}
			require.True(t, committee[header.Coinbase], "block %d: the proposer %s is not in the committee", number, header.Coinbase)
			if number == 30 {
				require.NotNil(t, header.Epoch, "block 30 ends the first epoch: it has the next one")
				require.Equal(t, uint64(0), header.Epoch.PreviousEpochBlock.Uint64(), "the previous epoch head of the second epoch is the genesis")
				require.Equal(t, uint64(60), header.Epoch.NextEpochBlock.Uint64())
			}
		}
	}
}

func writeZBFTGenesis(t *testing.T, dir string, nodes []*node) string {
	return writeZBFTGenesisWith(t, dir, nodes, "")
}

func writeZBFTGenesisWith(t *testing.T, dir string, nodes []*node, transport string) string {
	alloc := map[string]interface{}{}
	var stakers []map[string]interface{}
	for _, n := range nodes {
		key := n.blsKey.PublicKey().Marshal() // the chain keeps no enode of a staker: the consensus messages travel on the engine channel
		stakers = append(stakers, map[string]interface{}{
			"address": n.address.Hex(), "seats": 1, "consensusKey": hexutil.Encode(key),
			"pop": hexutil.Encode(n.blsKey.POPProof(staking.POPMessage(big.NewInt(chainID), n.address, key)).Marshal()),
		})
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	zbft := map[string]interface{}{
		"block-period": 1, "epoch-period": zbftEpochPeriod, "seat-size": seatSize, "unbonding-period": zbftUnbondingPeriod, "stakers": stakers,
	}
	if transport != "" {
		zbft["transport"] = transport
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": false,
			"zbft": zbft,
		},
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}

// The staking works through transactions to the staking account: a staker bonds more seats, one unbond is refused (it would
// leave three stakers) and one is accepted, the coin comes back with a claim after the unbonding period, and the committee
// of the next epoch has the seats which the staking has then.
func TestZBFTStaking(t *testing.T) {
	nw := startZBFT(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)
	staker := nodes[0]
	account := func(a common.Address, tag string) *big.Int {
		var b hexutil.Big
		require.NoError(t, nodes[1].client.Call(&b, "eth_getBalance", a, tag))
		return b.ToInt()
	}
	coin := big.NewInt(seatSize)
	send := func(from *node, value *big.Int, data string, status uint64) txReceipt {
		return sendAndWaitStatus(t, nodes, indexOf(nodes, from), map[string]interface{}{
			"from": from.address, "to": params.ZBFTStakingAddress, "value": hexutil.EncodeBig(value), "data": data, "gas": "0x7a120", "gasPrice": "0x3b9aca00",
		}, status)
	}
	base := account(params.ZBFTStakingAddress, "latest")
	require.Equal(t, new(big.Int).Mul(big.NewInt(4), coin), base, "the stake of the genesis: four seats")

	// bond two more seats
	send(staker, new(big.Int).Mul(big.NewInt(2), coin), "0x0100", 1)
	require.Equal(t, new(big.Int).Mul(big.NewInt(6), coin), account(params.ZBFTStakingAddress, "latest"))
	// half a seat is refused: the coin goes back
	before := account(params.ZBFTStakingAddress, "latest")
	send(staker, new(big.Int).Div(coin, big.NewInt(2)), "0x0100", 0)
	require.Equal(t, before, account(params.ZBFTStakingAddress, "latest"))
	// a staker with one seat can not leave: four stakers would be three
	send(nodes[1], big.NewInt(0), "0x020000000000000001", 0)
	// the staker with three seats unbonds one
	unbonded := send(staker, big.NewInt(0), "0x020000000000000001", 1)
	require.Equal(t, new(big.Int).Mul(big.NewInt(6), coin), account(params.ZBFTStakingAddress, "latest"), "the coin waits in the queue")
	// a claim before the unbonding period is refused
	send(staker, big.NewInt(0), "0x03", 0)

	// the epoch which starts after block 30 has the seats: 3 - 1 = 2 for the staker, 1 for the others
	waitForBlock(t, nodes, 31)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	header, err := ethclient.NewClient(nodes[2].client).HeaderByNumber(ctx, big.NewInt(30))
	require.NoError(t, err)
	require.NotNil(t, header.Epoch, "block 30 ends the epoch")
	power := map[common.Address]int64{}
	for _, m := range header.Epoch.Committee.Members {
		power[m.Address] = m.VotingPower.Int64()
	}
	require.Equal(t, int64(2), power[staker.address])
	for _, n := range nodes[1:] {
		require.Equal(t, int64(1), power[n.address])
	}

	// the coin comes back after the unbonding period
	waitForBlock(t, nodes, unbonded.BlockNumber.ToInt().Uint64()+zbftUnbondingPeriod+1)
	claimBefore := account(staker.address, "latest")
	send(staker, big.NewInt(0), "0x03", 1)
	require.Equal(t, new(big.Int).Mul(big.NewInt(5), coin), account(params.ZBFTStakingAddress, "latest"), "the seat left the account")
	require.True(t, account(staker.address, "latest").Cmp(new(big.Int).Add(claimBefore, new(big.Int).Div(coin, big.NewInt(2)))) > 0, "the coin of a seat went back to the staker")
	// the chain went on through all of it
	waitForBlock(t, nodes, 45)
	checkZBFTChain(t, nodes, 40)
}

func indexOf(nodes []*node, n *node) int {
	for i := range nodes {
		if nodes[i] == n {
			return i
		}
	}
	return -1
}

// startRelay starts a full node which is not a validator (no stake, no key in the committee, no mining) with the genesis of the network.
func startRelay(t *testing.T, nw *network, genesis string, name string) *node {
	return startRelayAPI(t, nw, genesis, name, "eth,net,web3,admin")
}

// startRelayAPI is startRelay with the list of the RPC modules the node serves (a test which reads the state of a stage B chain from it
// needs zbft).
func startRelayAPI(t *testing.T, nw *network, genesis string, name string, rpcAPI string) *node {
	return startRelayWith(t, nw, genesis, name, rpcAPI)
}

// startRelayWith is startRelayAPI with more arguments of geth.
func startRelayWith(t *testing.T, nw *network, genesis string, name string, rpcAPI string, extra ...string) *node {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	ports := freePorts(t, 2)
	n := &node{dir: filepath.Join(nw.dir, name), key: key, address: crypto.PubkeyToAddress(key.PublicKey), p2pPort: ports[0], rpcPort: ports[1]}
	require.NoError(t, os.MkdirAll(n.dir, 0700))
	require.NoError(t, ioutil.WriteFile(filepath.Join(n.dir, "nodekey"), []byte(fmt.Sprintf("%x", crypto.FromECDSA(key))), 0600))
	run(t, nw.root, nw.geth, "--datadir", n.dir, "init", genesis)
	args := []string{"--datadir", n.dir, "--nodekey", filepath.Join(n.dir, "nodekey"), "--networkid", fmt.Sprint(chainID),
		"--port", fmt.Sprint(n.p2pPort), "--nat", "none", "--nodiscover",
		"--rpc", "--rpcaddr", "127.0.0.1", "--rpcport", fmt.Sprint(n.rpcPort), "--rpcapi", rpcAPI,
		"--ipcdisable", "--nousb", "--syncmode", "full"}
	args = append(args, extra...)
	nw.stops = append(nw.stops, start(t, n.dir, "geth.log", nil, nw.geth, args...))
	eventually(t, 60*time.Second, "rpc endpoint of the relay", func() error {
		client, err := rpc.Dial(fmt.Sprintf("http://127.0.0.1:%d", n.rpcPort))
		if err != nil {
			return err
		}
		n.client = client
		_, err = blockNumber(client)
		return err
	})
	return n
}

func enodeOf(n *node) string {
	return enode.NewV4(&n.key.PublicKey, []byte{127, 0, 0, 1}, n.p2pPort, n.p2pPort).URLv4()
}

// On the engine transport the validators need no connection to each other: here each is connected to the relays only (no validator is
// a peer of another validator), and the chain goes on: the votes travel through nodes which are not in the committee, which check
// and send them on. The relays have the same chain.
func TestZBFTEngineTransportThroughRelays(t *testing.T) {
	nw := newNetwork(t)
	genesis := writeZBFTGenesisWith(t, nw.dir, nw.nodes, "engine")
	nw.startValidators(genesis, "eth,net,web3,personal,zbft,zbftadmin,admin")
	relays := []*node{startRelay(t, nw, genesis, "r0"), startRelay(t, nw, genesis, "r1")}
	for _, v := range nw.nodes {
		for _, r := range relays {
			var added bool
			require.NoError(t, v.client.Call(&added, "admin_addPeer", enodeOf(r)))
		}
	}
	var added bool
	require.NoError(t, relays[0].client.Call(&added, "admin_addPeer", enodeOf(relays[1])))

	time.Sleep(8 * time.Second)
	for i, v := range append(append([]*node{}, nw.nodes...), relays...) {
		var peers []struct {
			ID   string   `json:"id"`
			Caps []string `json:"caps"`
		}
		require.NoError(t, v.client.Call(&peers, "admin_peers"))
		for _, p := range peers {
			t.Logf("node %d peer %s caps %v", i, p.ID[:8], p.Caps)
		}
	}
	waitForBlock(t, nw.nodes, 12)
	waitForBlock(t, relays, 12)
	all := append(append([]*node{}, nw.nodes...), relays...)
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	var reference string
	for i, n := range all {
		var block struct {
			Hash string `json:"hash"`
		}
		require.NoError(t, n.client.Call(&block, "eth_getBlockByNumber", hexutil.EncodeUint64(head-3), false))
		if i == 0 {
			reference = block.Hash
		}
		require.Equal(t, reference, block.Hash, "node %d", i)
	}
	// no validator is a peer of another validator
	for _, v := range nw.nodes {
		var peers []struct {
			ID string `json:"id"`
		}
		require.NoError(t, v.client.Call(&peers, "admin_peers"))
		for _, p := range peers {
			for _, other := range nw.nodes {
				if other != v {
					require.NotEqual(t, enode.PubkeyToIDV4(&other.key.PublicKey).String(), p.ID, "a validator is a peer of a validator")
				}
			}
		}
	}
}

// termNode is a node of a chain with terms: its seal key of the term 0 and, for the term 1, a seal key and a BLS key, with their proofs.
type termNode struct {
	seal     *ecdsa.PrivateKey
	keyFile  string // --zbft.sealkey
	keysFile string // --zbft.keys (the keys of the terms)
	next     staking.TermKeyInput
	nextSeal *ecdsa.PrivateKey
	nextBLS  blst.SecretKey
	later    []laterKey // the keys of the terms 2, 3... (network.termsAhead of them), in the order of the terms
}

// laterKey is a key of a term after the term 1: its proofs for the registration, and the keys which the node loads.
type laterKey struct {
	term uint64
	in   staking.TermKeyInput
	seal *ecdsa.PrivateKey
	bls  blst.SecretKey
}

func termProofs(t *testing.T, term uint64, staker common.Address, seal *ecdsa.PrivateKey, bls blst.SecretKey) staking.TermKeyInput {
	sealAddr := crypto.PubkeyToAddress(seal.PublicKey)
	pub := bls.PublicKey().Marshal()
	msg := staking.TermKeyMessage(big.NewInt(chainID), term, staker, sealAddr, pub)
	sealSig, err := crypto.Sign(crypto.Keccak256(msg), seal)
	require.NoError(t, err)
	return staking.TermKeyInput{Seal: sealAddr, BLS: pub, POP: bls.POPProof(msg).Marshal(), SealSig: sealSig}
}

// startTermNetwork starts a chain with terms of `termLength` blocks on the engine transport: the term 0 keys of every node are in the
// genesis (a seal key made for it, the BLS key of the node as its BLS key, a staker key which is another BLS key), and each node has
// the keys of the term 1 too (they are registered by a transaction, and the node takes them when the term 1 starts).
func startTermNetwork(t *testing.T, termLength uint64) (*network, []termNode) {
	return startTermNetworkLottery(t, termLength, false)
}

// startTermNetworkLottery is startTermNetwork with the lottery of the proposer on or off.
func startTermNetworkLottery(t *testing.T, termLength uint64, lottery bool) (*network, []termNode) {
	return startTermNetworkWith(t, termLength, lottery, nil)
}

// startTermNetworkWith is startTermNetworkLottery with a function which changes the network before the nodes start.
func startTermNetworkWith(t *testing.T, termLength uint64, lottery bool, setup func(nw *network)) (*network, []termNode) {
	nw := newNetwork(t)
	if setup != nil {
		setup(nw)
	}
	terms := make([]termNode, len(nw.nodes))
	stakers := []map[string]interface{}{}
	alloc := map[string]interface{}{}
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
		fileKeys := []map[string]interface{}{{
			"term": 1, "seal": hexutil.Encode(crypto.FromECDSA(nextSeal)), "bls": hexutil.Encode(nextBLS.Marshal()),
		}}
		var later []laterKey
		for term := uint64(2); term < 2+nw.termsAhead; term++ {
			ls, err := crypto.GenerateKey()
			require.NoError(t, err)
			lb, err := blst.RandKey()
			require.NoError(t, err)
			later = append(later, laterKey{term: term, in: termProofs(t, term, n.address, ls, lb), seal: ls, bls: lb})
			fileKeys = append(fileKeys, map[string]interface{}{"term": term, "seal": hexutil.Encode(crypto.FromECDSA(ls)), "bls": hexutil.Encode(lb.Marshal())})
		}
		writeJSON(t, keysFile, fileKeys)
		terms[i] = termNode{seal: seal, keyFile: keyFile, keysFile: keysFile, next: termProofs(t, 1, n.address, nextSeal, nextBLS), nextSeal: nextSeal, nextBLS: nextBLS, later: later}
		first := termProofs(t, 0, n.address, seal, n.blsKey) // the BLS key of the node is the BLS key of its term key 0
		// the key which the staker bonded with is another one: a BLS key is used once
		stakerKey, err := blst.RandKey()
		require.NoError(t, err)
		sk := stakerKey.PublicKey().Marshal()
		stakers = append(stakers, map[string]interface{}{
			"address": n.address.Hex(), "seats": 1, "consensusKey": hexutil.Encode(sk),
			"pop": hexutil.Encode(stakerKey.POPProof(staking.POPMessage(big.NewInt(chainID), n.address, sk)).Marshal()),
			"termKeys": []map[string]interface{}{{
				"seal": first.Seal.Hex(), "bls": hexutil.Encode(first.BLS), "pop": hexutil.Encode(first.POP), "sealSig": hexutil.Encode(first.SealSig),
			}},
		})
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	for a, balance := range nw.extraAlloc {
		alloc[a.Hex()] = map[string]string{"balance": balance}
	}
	genesis := filepath.Join(nw.dir, "genesis.json")
	zbftConfig := map[string]interface{}{
		"block-period": 1, "epoch-period": zbftEpochPeriod, "seat-size": seatSize, "unbonding-period": zbftUnbondingPeriod,
		"transport": "engine", "term-length": termLength, "term-freeze": 60, "stakers": stakers,
		"lottery": lottery, "lottery-winners": 2, "lottery-window-ms": 150,
	}
	for k, v := range nw.zbftExtra {
		zbftConfig[k] = v
	}
	writeJSON(t, genesis, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": false,
			"zbft": zbftConfig,
		},
		"difficulty": "0x1", "gasLimit": "0x20000000", "alloc": alloc,
	})
	nw.nodeArgs = func(i int, n *node) []string {
		return []string{"--zbft.sealkey", terms[i].keyFile, "--zbft.keys", terms[i].keysFile, "--zbft.payout", n.address.Hex()}
	}
	nw.startValidators(genesis, "eth,net,web3,personal,zbft,zbftadmin,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		}
	}
	return nw, terms
}

// registerKeys is the transaction of a staker which registers a key for the next term (staking operation 0x04).
func registerKeys(t *testing.T, nw *network, i int, term uint64, k staking.TermKeyInput, status uint64) txReceipt {
	return registerKeysFrom(t, nw, i, nw.nodes[i].address, term, k, status)
}

// registerKeysFrom sends the registration of a key of a term from an account of the node i (the account of the staker, which may not be a node's).
func registerKeysFrom(t *testing.T, nw *network, i int, from common.Address, term uint64, k staking.TermKeyInput, status uint64) txReceipt {
	data := make([]byte, 0, 10+20+48+96+65)
	data = append(data, vm.StakingOpTermKeys)
	data = append(data, hexutil.MustDecode(fmt.Sprintf("0x%016x", term))...)
	data = append(data, 1)
	data = append(data, k.Seal.Bytes()...)
	data = append(data, k.BLS...)
	data = append(data, k.POP...)
	data = append(data, k.SealSig...)
	return sendAndWaitStatus(t, nw.nodes, i, map[string]interface{}{
		"from": from, "to": params.ZBFTStakingAddress, "data": hexutil.Encode(data), "gas": "0x7a120", "gasPrice": "0x3b9aca00",
	}, status)
}

// A chain with terms: each node votes and proposes with a term key (a seal key and a BLS key made for it) which is not its node key and
// not the address of its staker; the committee is made of the term keys; the fees go to the staker. The chain runs, every proposer is a
// term key, the coinbase of a block is the staker of the key which proposed it.
func TestZBFTTermKeys(t *testing.T) {
	nw, terms := startTermNetwork(t, 3000)
	waitForBlock(t, nw.nodes, 40) // past the first epoch boundary: the committee of the keys is read from the state
	sealOf := map[common.Address]common.Address{}
	for i, n := range nw.nodes {
		sealOf[crypto.PubkeyToAddress(terms[i].seal.PublicKey)] = n.address // seal address -> staker
	}
	for number := int64(1); number <= 40; number++ {
		var raw json.RawMessage
		require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(uint64(number)), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		signer, err := types.ECRecover(&header)
		require.NoError(t, err)
		staker, ok := sealOf[signer]
		require.True(t, ok, "block %d is signed by %s which is not a term key of the genesis", number, signer.Hex())
		require.Equal(t, staker, header.Coinbase, "block %d: the fees go to the staker of the key", number)
		require.NotEqual(t, signer, header.Coinbase, "the term key is not the staker")
	}
}

// The keys of the next term are registered by the stakers, and when the term changes the nodes take them: the committee of the new
// term is made of the new keys, and the chain goes on with them. A registration with a proof made for another staker is refused.
func TestZBFTTermRotation(t *testing.T) {
	const termLength = 90 // three epochs: the registration closes at the block 30 (60 blocks before the term 1 which starts at 91)
	nw, terms := startTermNetwork(t, termLength)
	waitForBlock(t, nw.nodes, 5)
	// a key which node 1 made for itself is not accepted from node 0 (the proof names the staker)
	registerKeys(t, nw, 0, 1, terms[1].next, 0)
	for i := range nw.nodes {
		registerKeys(t, nw, i, 1, terms[i].next, 1)
	}
	// a second registration of the same key is refused
	registerKeys(t, nw, 0, 1, terms[0].next, 0)

	// the term 1 starts at 91: the blocks after it are signed by the new keys, and the first term-0 epoch boundaries went before
	waitForBlock(t, nw.nodes, 60) // a wait is 90 seconds and a block takes one: 95 blocks in one wait have no margin on a loaded machine
	waitForBlock(t, nw.nodes, 100)
	newSeals := map[common.Address]common.Address{}
	oldSeals := map[common.Address]bool{}
	for i, n := range nw.nodes {
		newSeals[terms[i].next.Seal] = n.address
		oldSeals[crypto.PubkeyToAddress(terms[i].seal.PublicKey)] = true
	}
	for number := uint64(1); number <= 100; number++ {
		var raw json.RawMessage
		require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		signer, err := types.ECRecover(&header)
		require.NoError(t, err)
		if number <= termLength {
			require.True(t, oldSeals[signer], "block %d is signed by %s: a key of the term 0 is expected", number, signer.Hex())
		} else {
			staker, ok := newSeals[signer]
			require.True(t, ok, "block %d is signed by %s: a key of the term 1 is expected", number, signer.Hex())
			require.Equal(t, staker, header.Coinbase)
		}
	}
	checkZBFTChain(t, nw.nodes, 40)

	// the window of the evidence of the term 0 closed at the block 100 (the unbonding period is 10): its keys are deleted from the state,
	// and a node which syncs the whole chain from the genesis gets through that block to the same chain
	waitForBlock(t, nw.nodes, 110)
	for _, n := range nw.nodes {
		var pruned uint64
		require.NoError(t, n.client.Call(&pruned, "zbft_getPrunedTerms"))
		require.GreaterOrEqual(t, pruned, uint64(1), "the keys of the term 0 are deleted")
	}
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	late := startRelay(t, nw, nw.genesisFile, "late")
	var added bool
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[0])))
	waitForBlock(t, []*node{late}, head)
	var want, got types.Header
	var raw json.RawMessage
	require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(head), false))
	require.NoError(t, json.Unmarshal(raw, &want))
	require.NoError(t, late.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(head), false))
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Equal(t, want.Hash(), got.Hash(), "the node which synced from the genesis has the same chain")
	require.Equal(t, want.Root, got.Root, "and the same state, with the keys deleted")
}

// A staker which is no node's joins and leaves a chain with terms, on real processes: it bonds a seat with a BLS key, registers a term key
// for the term 1 and is in the committee of the term 1 (a fifth key which no node runs: silent, and the four others are a quorum of five);
// it unbonds, and its claim is refused after the unbonding period (10 blocks) for as long as the evidence against its key can come (until the
// block 191) and until the keys of its last term are settled: only then the seat is paid back. The chain goes through the terms 1 and 2
// meanwhile. The two parts of the lock (the release after the window, and the wait for the settlement of the keys, which is a rule of a chain
// which measures its keys: the reward share is on for it) each hold the claim alone in this run, and the settlement is done in the block after
// the window closes, so this test shows the two together and not each alone: removing both makes it fail, removing one does not. Each alone is
// shown by the unit tests (`TestUnbondIsLockedUntilTheEvidenceWindowOfTheKeysCloses`, `TestAClaimCannotOutrunTheSettlement`).
func TestZBFTStakerJoinsAndLeavesAcrossTerms(t *testing.T) {
	const termLength = 90 // the term 1 is the blocks 91 to 180, its evidence window ends at 190 (the unbonding period is 10)
	// the staker's account is in the genesis: SmiloPay grows with the coin of an account over blocks, and a transaction needs it for its whole gas
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	addr := crypto.PubkeyToAddress(key.PublicKey)
	nw, terms := startTermNetworkWith(t, termLength, false, func(nw *network) {
		nw.termsAhead = 1 // the keys of the term 2 of the four nodes
		nw.zbftExtra = map[string]interface{}{"reward-share-bps": 5000}
		nw.extraAlloc = map[common.Address]string{addr: "0x100000000000000000000000000000000"}
	})
	waitForBlock(t, nw.nodes, 3)
	via := nw.nodes[0]
	account := func(a common.Address) *big.Int {
		var b hexutil.Big
		require.NoError(t, via.client.Call(&b, "eth_getBalance", a, "latest"))
		return b.ToInt()
	}
	seat := big.NewInt(seatSize)
	// the staking account holds the seats and, on a chain which sets fees aside, a share of the fees: the seats are what it holds, up to that
	requireSeats := func(n int64, msg string) {
		held := account(params.ZBFTStakingAddress)
		low := new(big.Int).Mul(big.NewInt(n), seat)
		require.True(t, held.Cmp(low) >= 0 && held.Cmp(new(big.Int).Add(low, new(big.Int).Div(seat, big.NewInt(100)))) < 0, "%s: the account holds %s, %d seats are %s", msg, held, n, low)
	}
	requireSeats(4, "the stake of the genesis")

	// the staker: an account which is no node's, imported and unlocked on node 0
	var imported common.Address
	require.NoError(t, via.client.Call(&imported, "personal_importRawKey", hex.EncodeToString(crypto.FromECDSA(key)), keyPassword))
	require.Equal(t, addr, imported)
	var unlocked bool
	require.NoError(t, via.client.Call(&unlocked, "personal_unlockAccount", addr, keyPassword, 0))
	require.True(t, unlocked)
	send := func(data string, value *big.Int, status uint64) txReceipt {
		return sendAndWaitStatus(t, nw.nodes, 0, map[string]interface{}{
			"from": addr, "to": params.ZBFTStakingAddress, "value": hexutil.EncodeBig(value), "data": data, "gas": "0x7a120", "gasPrice": "0x3b9aca00",
		}, status)
	}

	// it bonds a seat with a BLS key of its own (a proof of possession for the chain, the staker and the key)
	consensusKey, err := blst.RandKey()
	require.NoError(t, err)
	pub := consensusKey.PublicKey().Marshal()
	pop := consensusKey.POPProof(staking.POPMessage(big.NewInt(chainID), addr, pub)).Marshal()
	send(hexutil.Encode(append(append([]byte{vm.StakingOpBond, 1}, pub...), pop...)), seat, 1)
	requireSeats(5, "five seats")

	// it registers a key of its own for the term 1, as the four nodes do (the registration of the term 1 closes at the block 30)
	sealKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	blsKey, err := blst.RandKey()
	require.NoError(t, err)
	mine := termProofs(t, 1, addr, sealKey, blsKey)
	head, err := blockNumber(via.client)
	require.NoError(t, err)
	require.Less(t, head, uint64(25), "the registrations of the term 1 are in time")
	registerKeysFrom(t, nw, 0, addr, 1, mine, 1)
	for i := range nw.nodes {
		registerKeys(t, nw, i, 1, terms[i].next, 1)
	}

	// the committee of the term 1 (its first epoch is chosen by the block 90) has five keys: the four of the nodes and the staker's
	waitForBlock(t, nw.nodes, 60)
	waitForBlock(t, nw.nodes, 95)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	header, err := ethclient.NewClient(via.client).HeaderByNumber(ctx, big.NewInt(90))
	cancel()
	require.NoError(t, err)
	require.NotNil(t, header.Epoch, "block 90 ends an epoch")
	members := map[common.Address]bool{}
	for _, m := range header.Epoch.Committee.Members {
		members[m.Address] = true
	}
	require.Len(t, members, 5, "four nodes and the staker")
	require.True(t, members[crypto.PubkeyToAddress(sealKey.PublicKey)], "the key of the staker is in the committee of the term 1")
	for i := range nw.nodes {
		require.True(t, members[terms[i].next.Seal], "node %d", i)
	}

	// the four nodes register their keys of the term 2 (the staker does not; the registration closes at the block 120), and the staker unbonds
	// its seat
	for i := range nw.nodes {
		registerKeys(t, nw, i, 2, terms[i].later[0].in, 1)
	}
	unbonded := send("0x020000000000000001", big.NewInt(0), 1)
	requireSeats(5, "the seat waits in the queue")

	// past the unbonding period (10 blocks) and before the end of the evidence window of its key (190): the claim is refused and nothing moves
	eventually(t, 6*time.Minute, "the block after the unbonding period", func() error {
		number, err := blockNumber(via.client)
		if err == nil && uint64(number) < unbonded.BlockNumber.ToInt().Uint64()+zbftUnbondingPeriod+5 {
			err = fmt.Errorf("at block %d", number)
		}
		return err
	})
	send("0x03", big.NewInt(0), 0)
	requireSeats(5, "the claim paid nothing: the keys of the term 1 are not settled")

	// after the window of the term 1 and the settlement of its keys the seat is paid back
	eventually(t, 8*time.Minute, "the keys of the terms 0 and 1 are deleted", func() error {
		var pruned uint64
		if err := via.client.Call(&pruned, "zbft_getPrunedTerms"); err != nil {
			return err
		}
		if pruned < 2 {
			return fmt.Errorf("%d terms deleted", pruned)
		}
		return nil
	})
	before := account(addr)
	send("0x03", big.NewInt(0), 1)
	requireSeats(4, "the seat left the account")
	require.True(t, account(addr).Cmp(new(big.Int).Add(before, new(big.Int).Div(seat, big.NewInt(2)))) > 0, "the coin of the seat went back to the staker")

	// the term 2 was run by the four nodes alone, with the keys they registered
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	header2, err := ethclient.NewClient(via.client).HeaderByNumber(ctx2, big.NewInt(185))
	cancel2()
	require.NoError(t, err)
	signer, err := types.ECRecover(header2)
	require.NoError(t, err)
	later := map[common.Address]bool{}
	for i := range nw.nodes {
		later[terms[i].later[0].in.Seal] = true
	}
	require.True(t, later[signer], "the block 185 is signed by a key of the term 2, not by %s", signer.Hex())
	checkZBFTChain(t, nw.nodes, 100)
}

// With the lottery of the proposer, the members which win the ticket of a round propose next to the proposer of the round and the
// members prevote the best ticket: the chain goes on at the pace of the chain with a single proposer, every member's blocks are in it,
// and the blocks are signed by the term keys.
func TestZBFTLottery(t *testing.T) {
	nw, terms := startTermNetworkLottery(t, 3000, true)
	start := time.Now()
	waitForBlock(t, nw.nodes, 60)
	elapsed := time.Since(start)
	require.Less(t, elapsed.Seconds(), 150.0, "60 blocks with the lottery took too long")
	sealOf := map[common.Address]common.Address{}
	for i, n := range nw.nodes {
		sealOf[crypto.PubkeyToAddress(terms[i].seal.PublicKey)] = n.address
	}
	proposers := map[common.Address]int{}
	for number := int64(1); number <= 60; number++ {
		var raw json.RawMessage
		require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(uint64(number)), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		signer, err := types.ECRecover(&header)
		require.NoError(t, err)
		_, ok := sealOf[signer]
		require.True(t, ok, "block %d is signed by %s which is not a term key", number, signer.Hex())
		proposers[signer]++
	}
	require.Len(t, proposers, len(nw.nodes), "every member proposed some block: %v", proposers)
	// the lottery engaged: more proposals were sent than blocks were made (the winners propose next to the proposer of the round)
	sent := 0
	for _, n := range nw.nodes {
		logs, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
		require.NoError(t, err)
		sent += strings.Count(string(logs), "MessageEvent(Proposal): Sent")
	}
	require.Greater(t, sent, 60*3/2, "proposals sent by the %d nodes: the lottery did not add proposals", len(nw.nodes))
	t.Logf("proposals sent: %d for 60 blocks", sent)
	// every node has the same chain
	var want common.Hash
	for i, n := range nw.nodes {
		var raw map[string]interface{}
		require.NoError(t, n.client.Call(&raw, "eth_getBlockByNumber", "0x3c", false))
		h := common.HexToHash(raw["hash"].(string))
		if i == 0 {
			want = h
		}
		require.Equal(t, want, h, "node %d has another block 60", i)
	}
}

// A term key which signs two prevotes for the same round is punished: anybody sends the evidence to the staking account, the staker has
// the debt of 10% of its stake, is jailed for two terms, the key is guilty, and the reporter earns a share. The committee has four members
// here, so the chain keeps the guilty key in the committee (a committee of three is not one) and goes on past the next epoch.
func TestZBFTEquivocationEvidence(t *testing.T) {
	nw, terms := startTermNetwork(t, 3000)
	waitForBlock(t, nw.nodes, 12)
	accused, reporter := 1, 0
	seal := crypto.PubkeyToAddress(terms[accused].seal.PublicKey)
	// the evidence is for a block which is made and not older than the unbonding period (10 blocks here)
	var head hexutil.Uint64
	require.NoError(t, nw.nodes[0].client.Call(&head, "eth_blockNumber"))
	height := uint64(head) - 1
	statement := func(value common.Hash) staking.Statement {
		in := message.VoteSignatureInput(height, 0, message.PrevoteCode, value)
		// the BLS key of the term key 0 of a node is its node key (startTermNetwork)
		return staking.Statement{Code: message.PrevoteCode, Height: height, Round: 0, Value: value, Sig: nw.nodes[accused].blsKey.Sign(in[:]).Marshal()}
	}
	ev := staking.EvidenceFor(seal, statement(common.Hash{1}), statement(common.Hash{2}))
	raw, err := staking.EncodeEvidence(ev)
	require.NoError(t, err)
	data := append([]byte{vm.StakingOpEvidence}, raw...)
	send := func(from int, data []byte, status uint64) {
		sendAndWaitStatus(t, nw.nodes, from, map[string]interface{}{
			"from": nw.nodes[from].address, "to": params.ZBFTStakingAddress, "data": hexutil.Encode(data), "gas": "0x100000", "gasPrice": "0x3b9aca00",
		}, status)
	}

	// a statement which is not signed by the key is refused, with no effect
	bad := staking.EvidenceFor(seal, statement(common.Hash{1}), statement(common.Hash{2}))
	bad.B.Value = common.Hash{3}
	badRaw, _ := staking.EncodeEvidence(bad)
	send(reporter, append([]byte{vm.StakingOpEvidence}, badRaw...), 0)
	var info map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[accused].address))
	require.Equal(t, "0x0", info["debtEquivocation"], "no penalty for a bad evidence")

	// the node sends it from its own account (the path of the evidence which the node finds: it builds, signs and pools the transaction)
	require.NoError(t, nw.nodes[reporter].client.Call(nil, "zbftadmin_reportEvidence", hexutil.Bytes(data)))
	eventually(t, 60*time.Second, "the evidence on the chain", func() error {
		if err := nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[accused].address); err != nil {
			return err
		}
		if info["debtEquivocation"] == "0x0" {
			return fmt.Errorf("not yet")
		}
		return nil
	})
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[accused].address))
	// one seat of the seat size: 10% of it
	want := new(big.Int).Div(big.NewInt(seatSize), big.NewInt(10))
	require.Equal(t, hexutil.EncodeBig(want), info["debtEquivocation"])
	require.Equal(t, float64(2), info["jailedUntilTerm"])
	var guilty bool
	require.NoError(t, nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", seal))
	require.True(t, guilty)
	var rep map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&rep, "zbft_getStaker", nw.nodes[reporter].address))
	require.Equal(t, hexutil.EncodeBig(new(big.Int).Div(want, big.NewInt(10))), rep["reward"], "the reporter earns 10% of the penalty")
	// the same key is not punished twice
	send(reporter, data, 0)

	// the chain goes on past the next epoch boundary with the committee it has
	waitForBlock(t, nw.nodes, 2*zbftEpochPeriod+5)
	var committee struct{ Members []interface{} }
	require.NoError(t, nw.nodes[0].client.Call(&committee, "zbft_getCommittee", hexutil.EncodeUint64(2*zbftEpochPeriod+3)))
	require.Len(t, committee.Members, 4)
}

// The beacon: every member reveals in its window of the epoch, the reveals are in the headers of the blocks and in the state, the seed of the
// epoch two ahead is made from them (it is not the fallback seed), nobody is fined, and all the nodes agree.
func TestZBFTBeacon(t *testing.T) {
	nw, _ := startTermNetwork(t, 3000)
	waitForBlock(t, nw.nodes, 45) // one block a second: a wait is 90 seconds at most
	waitForBlock(t, nw.nodes, 95) // the epochs 0, 1 and 2 (30 blocks each) are over at 90
	byEpoch := map[uint64]map[uint64]bool{}
	for number := uint64(1); number <= 95; number++ {
		var raw json.RawMessage
		require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		if header.Reveal == nil {
			continue
		}
		epoch := (number - 1) / zbftEpochPeriod
		require.Less(t, header.Reveal.Index, uint64(len(nw.nodes)))
		// the reveal is in the window of its member: 30 blocks, 4 members, windows of 7 (the last takes 9)
		window, ok := staking.RevealWindow(zbftEpochPeriod, number, len(nw.nodes))
		require.True(t, ok)
		require.Equal(t, window, header.Reveal.Index, "block %d", number)
		if byEpoch[epoch] == nil {
			byEpoch[epoch] = map[uint64]bool{}
		}
		require.False(t, byEpoch[epoch][header.Reveal.Index], "the member %d revealed twice in the epoch %d", header.Reveal.Index, epoch)
		byEpoch[epoch][header.Reveal.Index] = true
	}
	for epoch := uint64(0); epoch < 3; epoch++ {
		require.Len(t, byEpoch[epoch], len(nw.nodes), "every member revealed in the epoch %d: %v", epoch, byEpoch[epoch])
	}
	// the seeds: the same on every node, all different, and the ones made from reveals
	var seeds []common.Hash
	for epoch := uint64(0); epoch <= 4; epoch++ {
		var first beaconInfo
		for i, n := range nw.nodes {
			var info beaconInfo
			require.NoError(t, n.client.Call(&info, "zbft_getBeacon", epoch))
			require.True(t, info.Known, "the seed of the epoch %d", epoch)
			if i == 0 {
				first = info
				seeds = append(seeds, info.Seed)
			} else {
				require.Equal(t, first.Seed, info.Seed, "node %d, epoch %d", i, epoch)
			}
		}
	}
	for i := range seeds {
		for j := i + 1; j < len(seeds); j++ {
			require.NotEqual(t, seeds[i], seeds[j], "the seeds of the epochs %d and %d", i, j)
		}
	}
	// the reveals are mixed in: the seed of the epoch two ahead is not the fallback (what the chain would make with no reveal)
	for epoch := uint64(0); epoch+2 < uint64(len(seeds)); epoch++ {
		require.NotEqual(t, common.Hash(staking.FallbackSeed(draw.Seed(seeds[epoch+1]), epoch)), seeds[epoch+2], "the seed of the epoch %d has no reveal in it", epoch+2)
	}
	// nobody missed: no debt and no miss in a row
	for _, n := range nw.nodes {
		var info map[string]interface{}
		require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", n.address))
		require.Equal(t, "0x0", info["debtReveal"], "debt of %s", n.address.Hex())
	}
	checkZBFTChain(t, nw.nodes, 30)
}

type beaconInfo struct {
	Seed    common.Hash `json:"seed"`
	Known   bool        `json:"known"`
	Reveals []uint64    `json:"reveals"`
}

// The social recovery: two of the four members are gone for good and the quorum is lost, the chain halts. The operators of the others put a
// recovery fork in the config: from the block above the head the committee is the member which is alive, the dead stakers are jailed, and
// the chain goes on to the end of the epoch.
func TestZBFTRecovery(t *testing.T) {
	nw, terms := startTermNetwork(t, 3000)
	waitForBlock(t, nw.nodes, 35)
	nw.nodes[2].stopGeth()
	nw.nodes[3].stopGeth()

	// it halts: no block for a while
	time.Sleep(6 * time.Second)
	var head [2]uint64
	for i := range head {
		var err error
		head[i], err = blockNumber(nw.nodes[i].client)
		require.NoError(t, err)
	}
	time.Sleep(10 * time.Second)
	for i := range head {
		now, err := blockNumber(nw.nodes[i].client)
		require.NoError(t, err)
		require.Equal(t, head[i], now, "node %d made a block without the quorum", i)
	}
	fork := head[0]
	if head[1] > fork {
		fork = head[1]
	}
	fork++ // above the head of every node that is alive

	// the config of the fork: the member which is alive (the term key of node 0), and the stakers which are not
	var genesis map[string]interface{}
	raw, err := os.ReadFile(filepath.Join(nw.dir, "genesis.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &genesis))
	zbftCfg := genesis["config"].(map[string]interface{})["zbft"].(map[string]interface{})
	zbftCfg["recovery-forks"] = []map[string]interface{}{{
		"block": fork,
		"members": []map[string]interface{}{{
			"address": crypto.PubkeyToAddress(terms[0].seal.PublicKey).Hex(), "consensusKey": hexutil.Encode(nw.nodes[0].blsKey.PublicKey().Marshal()),
		}},
		"eject": []string{nw.nodes[2].address.Hex(), nw.nodes[3].address.Hex()},
	}}
	recovered := filepath.Join(nw.dir, "genesis-recovery.json")
	writeJSON(t, recovered, genesis)
	nw.restartGeth(0, recovered)
	nw.restartGeth(1, recovered)
	// the peers are not kept over a restart (no discovery, no static nodes): the node which is not in the committee follows the member
	var linked bool
	require.NoError(t, nw.nodes[1].client.Call(&linked, "admin_addPeer", enodeOf(nw.nodes[0])))

	// the chain goes on past the fork block, to the end of the epoch (60), with the one member
	last := nw.nodes[:2]
	waitForBlock(t, last, 58)
	seal := crypto.PubkeyToAddress(terms[0].seal.PublicKey)
	for number := fork; number <= 58; number++ {
		var raw json.RawMessage
		require.NoError(t, last[1].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		signer, err := types.ECRecover(&header)
		require.NoError(t, err)
		require.Equal(t, seal, signer, "block %d", number)
	}
	var committee struct{ Members []interface{} }
	require.NoError(t, last[1].client.Call(&committee, "zbft_getCommittee", hexutil.EncodeUint64(fork)))
	require.Len(t, committee.Members, 1)
	// before the fork the committee was the four
	require.NoError(t, last[1].client.Call(&committee, "zbft_getCommittee", hexutil.EncodeUint64(fork-1)))
	require.Len(t, committee.Members, 4)
	// the dead stakers are jailed until the term 2 (the term 0 and the two terms of the penalty), the live ones are not
	for i, want := range []float64{0, 0, 2, 2} {
		var info map[string]interface{}
		require.NoError(t, last[0].client.Call(&info, "zbft_getStaker", nw.nodes[i].address))
		require.Equal(t, want, info["jailedUntilTerm"], "node %d", i)
	}
	// both nodes agree on the chain
	var a, b types.Header
	for i, h := range []*types.Header{&a, &b} {
		var raw json.RawMessage
		require.NoError(t, last[i].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(58), false))
		require.NoError(t, json.Unmarshal(raw, h))
	}
	require.Equal(t, a.Hash(), b.Hash())

	// a node which is new syncs the chain from the genesis through the fork: it verifies the headers of the epoch of the recovery in
	// batches, against the committee of the fork
	late := startRelay(t, nw, recovered, "late")
	var added bool
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[0])))
	waitForBlock(t, []*node{late}, 58)
	var l types.Header
	var rawLate json.RawMessage
	require.NoError(t, late.client.Call(&rawLate, "eth_getBlockByNumber", hexutil.EncodeUint64(58), false))
	require.NoError(t, json.Unmarshal(rawLate, &l))
	require.Equal(t, a.Hash(), l.Hash(), "the node which synced has the chain of the recovery")
}

// restartAllGeth stops the geth process of every node (an interrupt: each one closes its database and its WAL) and starts them all again
// with the same arguments, on the genesis file which is given. The peers are not kept over a restart: they are added again.
func restartAllGeth(t *testing.T, nw *network, genesis string) {
	t.Helper()
	for _, n := range nw.nodes {
		n.interruptGeth()
	}
	for _, n := range nw.nodes {
		run(t, nw.root, nw.geth, "--datadir", n.dir, "init", genesis)
		stop, interrupt := startCmd(t, n.dir, "geth-restart.log", []string{"PRIVATE_CONFIG=" + filepath.Join(n.dir, "bb.ipc")}, nw.geth, n.gethArgs...)
		n.stopGeth, n.interruptGeth = stop, interrupt
		nw.stops = append(nw.stops, stop)
	}
	for i, n := range nw.nodes {
		n := n
		eventually(t, 60*time.Second, fmt.Sprintf("rpc endpoint of node %d after the restart", i), func() error {
			_, err := blockNumber(n.client)
			return err
		})
	}
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		}
	}
}

// Every validator is stopped and started again: the chain goes on from the head every node had (the databases and the WALs are the ones
// of the processes before), all nodes have the same blocks before and after, and nobody is fined for what the stop did (no equivocation,
// no missed reveal: the windows are by block, not by time).
func TestZBFTRestartOfAllValidators(t *testing.T) {
	nw, _ := startTermNetwork(t, 3000)
	nodes := nw.nodes
	waitForBlock(t, nodes, 12)
	before := make([]uint64, len(nodes))
	for i := range nodes {
		var err error
		before[i], err = blockNumber(nodes[i].client)
		require.NoError(t, err)
	}
	restartAllGeth(t, nw, filepath.Join(nw.dir, "genesis.json"))
	for i := range nodes {
		number, err := blockNumber(nodes[i].client)
		require.NoError(t, err)
		require.GreaterOrEqual(t, number+1, before[i], "node %d lost its chain over the restart", i)
	}
	const blocks = 50
	waitForBlock(t, nodes, blocks) // past the first epoch boundary (30), whose end makes the seed from the reveals of the nodes
	checkZBFTChain(t, nodes, blocks)
	for _, n := range nodes {
		var info map[string]interface{}
		require.NoError(t, nodes[0].client.Call(&info, "zbft_getStaker", n.address))
		require.Equal(t, "0x0", info["debtEquivocation"], "no equivocation of %s over the restart", n.address.Hex())
		require.Equal(t, "0x0", info["debtReveal"], "no missed reveal of %s over the restart", n.address.Hex())
		require.Equal(t, float64(0), info["jailedUntilTerm"])
	}
}

// A member which does not reveal is fined: one of the four validators is stopped, the chain goes on with the three, and at the end of an
// epoch the staker has a debt for the reveal it did not make and a miss in a row; the ones who revealed have neither. The seeds still
// come from the reveals of the three.
func TestZBFTBeaconFinesTheMemberWhichDoesNotReveal(t *testing.T) {
	nw, terms := startTermNetwork(t, 3000)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)
	nodes[3].stopGeth()
	alive := nodes[:3]
	waitForBlockWithin(t, alive, 70, 240*time.Second) // the epochs 0 and 1 (30 blocks each) are over at 60; a block of the stopped validator loses a round (about 88 s for 70 blocks)
	absent := terms[3].seal.PublicKey
	var missed uint64
	require.NoError(t, alive[0].client.Call(&missed, "zbft_getMissed", crypto.PubkeyToAddress(absent)))
	require.GreaterOrEqual(t, missed, uint64(1), "the member which did not reveal has a miss")
	var info map[string]interface{}
	require.NoError(t, alive[0].client.Call(&info, "zbft_getStaker", nodes[3].address))
	require.NotEqual(t, "0x0", info["debtReveal"], "the member which did not reveal owes the fine")
	for i := 0; i < 3; i++ {
		var ok map[string]interface{}
		require.NoError(t, alive[0].client.Call(&ok, "zbft_getStaker", nodes[i].address))
		require.Equal(t, "0x0", ok["debtReveal"], "node %d revealed: no fine", i)
		var m uint64
		require.NoError(t, alive[0].client.Call(&m, "zbft_getMissed", crypto.PubkeyToAddress(terms[i].seal.PublicKey)))
		require.Equal(t, uint64(0), m, "node %d revealed: no miss", i)
	}
	// the three nodes agree on the chain
	var ref common.Hash
	for i, n := range alive {
		var raw json.RawMessage
		require.NoError(t, n.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(65), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		if i == 0 {
			ref = header.Hash()
		}
		require.Equal(t, ref, header.Hash(), "node %d", i)
	}
}

// A recovery fork with four members: two of the four validators are down and the quorum is lost; the operators stop everything and
// start the four again with a fork whose committee is the four term keys (a fork re-seats a committee: the members are the ones of the
// config). The chain goes on from the fork block with a quorum of three of the four, the blocks carry the aggregate of three signatures
// (the one member of the other recovery test has a trivial one), and a node which is new syncs through the fork.
func TestZBFTRecoveryWithFourMembers(t *testing.T) {
	nw, terms := startTermNetwork(t, 3000)
	nodes := nw.nodes
	waitForBlock(t, nodes, 35)
	nodes[2].stopGeth()
	nodes[3].stopGeth()
	time.Sleep(6 * time.Second)
	fork := uint64(0)
	for _, n := range nodes[:2] {
		head, err := blockNumber(n.client)
		require.NoError(t, err)
		if head > fork {
			fork = head
		}
	}
	fork++ // above the head of every node

	var genesis map[string]interface{}
	raw, err := os.ReadFile(filepath.Join(nw.dir, "genesis.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &genesis))
	var members []map[string]interface{}
	for i, n := range nodes {
		members = append(members, map[string]interface{}{
			"address": crypto.PubkeyToAddress(terms[i].seal.PublicKey).Hex(), "consensusKey": hexutil.Encode(n.blsKey.PublicKey().Marshal()),
		})
	}
	genesis["config"].(map[string]interface{})["zbft"].(map[string]interface{})["recovery-forks"] = []map[string]interface{}{{"block": fork, "members": members}}
	recovered := filepath.Join(nw.dir, "genesis-recovery.json")
	writeJSON(t, recovered, genesis)
	restartAllGeth(t, nw, recovered)

	const last = 58 // the end of the epoch of the fork (blocks 31 to 60)
	waitForBlock(t, nodes, last)
	var committee struct{ Members []interface{} }
	require.NoError(t, nodes[0].client.Call(&committee, "zbft_getCommittee", hexutil.EncodeUint64(fork)))
	require.Len(t, committee.Members, 4)
	seals := map[common.Address]bool{}
	for i := range nodes {
		seals[crypto.PubkeyToAddress(terms[i].seal.PublicKey)] = true
	}
	var ref common.Hash
	for i, n := range nodes {
		for number := fork; number <= last; number++ {
			var raw json.RawMessage
			require.NoError(t, n.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
			var header types.Header
			require.NoError(t, json.Unmarshal(raw, &header))
			signer, err := types.ECRecover(&header)
			require.NoError(t, err)
			require.True(t, seals[signer], "block %d is sealed by a member of the fork", number)
			if number == last {
				if i == 0 {
					ref = header.Hash()
				}
				require.Equal(t, ref, header.Hash(), "node %d", i)
			}
		}
	}
	late := startRelay(t, nw, recovered, "late")
	var added bool
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nodes[0])))
	waitForBlock(t, []*node{late}, last)
	var rawLate json.RawMessage
	require.NoError(t, late.client.Call(&rawLate, "eth_getBlockByNumber", hexutil.EncodeUint64(last), false))
	var l types.Header
	require.NoError(t, json.Unmarshal(rawLate, &l))
	require.Equal(t, ref, l.Hash(), "the node which synced has the chain of the recovery")
}

// A partition in two halves of two validators: neither half has the quorum (three of four), so the chain stops on both sides and makes no
// block; when the halves are connected again the chain goes on, on one chain, and nobody is fined or jailed for the stop.
func TestZBFTPartitionAndHeal(t *testing.T) {
	nw, _ := startTermNetwork(t, 3000)
	nodes := nw.nodes
	waitForBlock(t, nodes, 8)
	sides := [][]*node{nodes[:2], nodes[2:]}
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			var removed bool
			require.NoError(t, a.client.Call(&removed, "admin_removePeer", enodeOf(b)))
			require.NoError(t, b.client.Call(&removed, "admin_removePeer", enodeOf(a)))
		}
	}
	for i, n := range nodes {
		n := n
		eventually(t, 30*time.Second, fmt.Sprintf("the partition of node %d", i), func() error {
			var peers []struct{ ID string }
			if err := n.client.Call(&peers, "admin_peers"); err != nil {
				return err
			}
			for _, p := range peers {
				for _, other := range sides[1-indexOfSide(sides, n)] {
					if p.ID == enode.PubkeyToIDV4(&other.key.PublicKey).String() {
						return fmt.Errorf("node %d is still a peer of a node of the other side", i)
					}
				}
			}
			return nil
		})
	}
	time.Sleep(6 * time.Second) // what was in flight
	frozen := make([]uint64, len(nodes))
	for i, n := range nodes {
		var err error
		frozen[i], err = blockNumber(n.client)
		require.NoError(t, err)
	}
	time.Sleep(20 * time.Second)
	for i, n := range nodes {
		number, err := blockNumber(n.client)
		require.NoError(t, err)
		require.Equal(t, frozen[i], number, "node %d made a block in a half without the quorum", i)
	}
	// connected again
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			var added bool
			require.NoError(t, a.client.Call(&added, "admin_addPeer", enodeOf(b)))
		}
	}
	top := frozen[0]
	for _, f := range frozen {
		if f > top {
			top = f
		}
	}
	waitForBlock(t, nodes, top+15)
	checkZBFTChain(t, nodes, int64(top)+10)
	for _, n := range nodes {
		var info map[string]interface{}
		require.NoError(t, nodes[0].client.Call(&info, "zbft_getStaker", n.address))
		require.Equal(t, "0x0", info["debtEquivocation"], "no equivocation of %s in the partition", n.address.Hex())
		require.Equal(t, float64(0), info["jailedUntilTerm"])
	}
}

func indexOfSide(sides [][]*node, n *node) int {
	for i, side := range sides {
		for _, m := range side {
			if m == n {
				return i
			}
		}
	}
	return -1
}

// A validator which signs two prevotes of one round (a geth built with the tag faulty and ZBFT_BYZANTINE=prevote: consensus/zbft/core/
// byzantine_on.go) is found by the other nodes, which send the evidence from their own accounts with no help: the key is guilty on the
// chain, the staker has the debt of its penalty and is jailed, and the chain goes on. This is the whole path: the detector of the core,
// the evidence list, the sender of the node, the transaction, the staking account.
func TestZBFTByzantineValidator(t *testing.T) {
	const byzantine = 3
	nw, terms := startTermNetworkWith(t, 3000, false, func(nw *network) {
		faulty := filepath.Join(nw.dir, "geth-faulty")
		cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
		cmd.Dir = nw.root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		nw.nodeGeth = func(i int) string {
			if i == byzantine {
				return faulty
			}
			return ""
		}
		nw.nodeEnv = func(i int) []string {
			if i == byzantine {
				return []string{"ZBFT_BYZANTINE=prevote"}
			}
			return nil
		}
	})
	seal := crypto.PubkeyToAddress(terms[byzantine].seal.PublicKey)
	eventually(t, 3*time.Minute, "the byzantine key proved guilty on the chain", func() error {
		var guilty bool
		if err := nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", seal); err != nil {
			return err
		}
		if !guilty {
			return fmt.Errorf("not guilty yet")
		}
		return nil
	})
	var info map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[byzantine].address))
	require.NotEqual(t, "0x0", info["debtEquivocation"], "the staker owes the penalty")
	// no honest key is guilty
	for i := range nw.nodes {
		if i == byzantine {
			continue
		}
		var guilty bool
		require.NoError(t, nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", crypto.PubkeyToAddress(terms[i].seal.PublicKey)))
		require.False(t, guilty, "node %d is honest", i)
	}
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, nw.nodes, head+15)
	checkZBFTChain(t, nw.nodes, 10)
}

// The rules of the paper, on real processes (slash-rule-bps): a node which prevotes a value that no proposal was made for breaks a rule
// (PVN) it can not justify. The others find it with their rule engine and put an accusation on the chain; the key has the window to prove its
// innocence, and does not; the chain punishes it when the window ends. No honest key is accused for good.
func TestZBFTRulesPunishAnUnjustifiedPrevote(t *testing.T) {
	const byzantine = 3
	nw, terms := startTermNetworkWith(t, 3000, false, func(nw *network) {
		faulty := filepath.Join(nw.dir, "geth-faulty")
		cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
		cmd.Dir = nw.root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		nw.nodeGeth = func(i int) string {
			if i == byzantine {
				return faulty
			}
			return ""
		}
		nw.nodeEnv = func(i int) []string {
			if i == byzantine {
				return []string{"ZBFT_BYZANTINE=prevote-unknown"}
			}
			return nil
		}
		nw.zbftExtra = map[string]interface{}{
			"unbonding-period": 300, "slash-rule-bps": 2000, "innocence-window": 30, "accountability-range": 128, "accountability-delta": 5,
		}
	})
	seal := crypto.PubkeyToAddress(terms[byzantine].seal.PublicKey)
	sawAccusation := false
	eventually(t, 4*time.Minute, "the byzantine key proved guilty on the chain", func() error {
		var acc map[string]interface{}
		if err := nw.nodes[0].client.Call(&acc, "zbft_getAccusation", seal); err == nil && acc != nil {
			sawAccusation = true
			require.Equal(t, "PVN", acc["rule"])
		}
		var guilty bool
		if err := nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", seal); err != nil {
			return err
		}
		if !guilty {
			return fmt.Errorf("not guilty yet")
		}
		return nil
	})
	require.True(t, sawAccusation, "the key was accused before it was punished")
	var info map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[byzantine].address))
	require.NotEqual(t, "0x0", info["debtEquivocation"], "the staker owes the penalty")
	for i := range nw.nodes {
		if i == byzantine {
			continue
		}
		var guilty bool
		require.NoError(t, nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", crypto.PubkeyToAddress(terms[i].seal.PublicKey)))
		require.False(t, guilty, "node %d is honest", i)
	}
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, nw.nodes, head+15)
	checkZBFTChain(t, nw.nodes, 10)
}

// The rules of the paper with only honest nodes: the rule engines run over a hundred blocks (the rounds of a network that is not perfect
// included) and no key is punished or owes anything. A key may have been accused and have answered: that is not a fault.
func TestZBFTRulesDoNotPunishHonestKeys(t *testing.T) {
	nw, terms := startTermNetworkWith(t, 3000, false, func(nw *network) {
		nw.zbftExtra = map[string]interface{}{
			"unbonding-period": 300, "slash-rule-bps": 2000, "innocence-window": 20, "accountability-range": 128, "accountability-delta": 5,
		}
	})
	// a hundred blocks take more than the 90 seconds of waitForBlock at one block a second
	eventually(t, 4*time.Minute, "block 100", func() error {
		number, err := blockNumber(nw.nodes[0].client)
		if err == nil && number < 100 {
			err = fmt.Errorf("at block %d", number)
		}
		return err
	})
	waitForBlock(t, nw.nodes, 100)
	for i, n := range nw.nodes {
		var guilty bool
		require.NoError(t, nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", crypto.PubkeyToAddress(terms[i].seal.PublicKey)))
		require.False(t, guilty, "node %d is honest", i)
		var info map[string]interface{}
		require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", n.address))
		require.Equal(t, "0x0", info["debtEquivocation"], "node %d owes nothing", i)
	}
	checkZBFTChain(t, nw.nodes, 50)
}

// The rules of the paper and the lottery together, with only honest nodes: several keys propose in a round (the winners next to the
// proposer), the detector of equivocations and the rule engines see them all, and no key is punished: no node logs an equivocation, no
// key is guilty and no staker owes anything after a hundred blocks. A key may have been accused and have answered: that is not a fault.
func TestZBFTLotteryDoesNotPunishHonestKeys(t *testing.T) {
	nw, terms := startTermNetworkWith(t, 3000, true, func(nw *network) {
		nw.zbftExtra = map[string]interface{}{
			"unbonding-period": 300, "slash-rule-bps": 2000, "innocence-window": 20, "accountability-range": 128, "accountability-delta": 5,
		}
	})
	eventually(t, 5*time.Minute, "block 100", func() error {
		number, err := blockNumber(nw.nodes[0].client)
		if err == nil && number < 100 {
			err = fmt.Errorf("at block %d", number)
		}
		return err
	})
	waitForBlock(t, nw.nodes, 100)
	// the lottery engaged: more proposals were sent than blocks were made, so there were rounds with several proposers (without it the
	// test would show nothing)
	sent := 0
	for _, n := range nw.nodes {
		logs, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
		require.NoError(t, err)
		require.NotContains(t, string(logs), "Equivocation detected", "the detector of node %s took honest proposals of several keys for an equivocation", n.address.Hex())
		sent += strings.Count(string(logs), "MessageEvent(Proposal): Sent")
	}
	require.Greater(t, sent, 100*3/2, "proposals sent by the %d nodes: the lottery did not add proposals", len(nw.nodes))
	t.Logf("proposals sent: %d for 100 blocks", sent)
	for i, n := range nw.nodes {
		var guilty bool
		require.NoError(t, nw.nodes[0].client.Call(&guilty, "zbft_isGuilty", crypto.PubkeyToAddress(terms[i].seal.PublicKey)))
		require.False(t, guilty, "node %d is honest", i)
		var info map[string]interface{}
		require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", n.address))
		require.Equal(t, "0x0", info["debtEquivocation"], "node %d owes nothing", i)
	}
	checkZBFTChain(t, nw.nodes, 50)
}

// The rewards of a term, on real processes: half of the fees of the blocks of the term go to the pool of the term, a validator which is
// stopped is absent from the activity proofs of the headers and is judged silent, and when the evidence window of the term closes the
// chain shares the pool equally between the active keys and the staker of the silent one owes the penalty. The coin only moves: the
// staking account holds the seats, the pool, the credits and nothing else.
func TestZBFTRewardsAndSilentKey(t *testing.T) {
	const silent = 3
	nw, terms := startTermNetworkWith(t, 90, false, func(nw *network) {
		nw.zbftExtra = map[string]interface{}{"reward-share-bps": 5000, "silent-bps": 500, "min-sample": 10}
	})
	balance := func() *big.Int {
		var b hexutil.Big
		require.NoError(t, nw.nodes[0].client.Call(&b, "eth_getBalance", params.ZBFTStakingAddress, "latest"))
		return b.ToInt()
	}
	staker := func(i int) map[string]interface{} {
		var info map[string]interface{}
		require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[i].address))
		return info
	}
	big0x := func(v interface{}) *big.Int {
		x, ok := new(big.Int).SetString(v.(string)[2:], 16)
		require.True(t, ok)
		return x
	}
	waitForBlock(t, nw.nodes, 8)
	// fees in the first term: plain transfers at a gas price of 1 gwei (isGasRefunded is false, so the producer is paid)
	for i := 0; i < 3; i++ {
		sendAndWaitStatus(t, nw.nodes, 0, map[string]interface{}{
			"from": nw.nodes[0].address, "to": nw.nodes[1].address, "value": "0x1", "gas": "0x5208", "gasPrice": "0x3b9aca00",
		}, 1)
	}
	var pool map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&pool, "zbft_getRewardPool", 0))
	require.Equal(t, 1, big0x(pool["pool"]).Sign(), "half of the fees are in the pool of the term 0")
	// the pool is in the account, on top of the four seats
	want := new(big.Int).Add(new(big.Int).Mul(big.NewInt(4), big.NewInt(seatSize)), big0x(pool["pool"]))
	require.Equal(t, want, balance(), "the staking account holds the seats and the pool and nothing else")

	// every staker registers its key for the term 1 (the freeze closes the registration 60 blocks before it): the chain goes on after block 90
	for i := range nw.nodes {
		registerKeys(t, nw, i, 1, terms[i].next, 1)
	}
	// a validator stops for the rest of the term: it is absent from the proofs
	nw.nodes[silent].stopGeth()
	honest := nw.nodes[:silent]
	// the three others make the blocks (one proposer in four is the stopped one: its rounds time out, so this takes minutes)
	eventually(t, 8*time.Minute, "block 60", func() error {
		n, err := blockNumber(nw.nodes[0].client)
		if err == nil && n < 60 {
			err = fmt.Errorf("at block %d", n)
		}
		return err
	})
	// the headers carry the activity proofs and the chain counts: the stopped key is absent from most of the blocks measured, the others from none
	var part map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&part, "zbft_getParticipation", crypto.PubkeyToAddress(terms[silent].seal.PublicKey)))
	t.Logf("participation of the stopped key at block 60: %v", part)
	var okPart map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&okPart, "zbft_getParticipation", crypto.PubkeyToAddress(terms[0].seal.PublicKey)))
	t.Logf("participation of an honest key at block 60: %v", okPart)
	require.Equal(t, float64(0), okPart["missed"], "an honest key is not absent from a proof")
	require.Greater(t, part["missed"], float64(10), "the stopped key is absent")
	eventually(t, 8*time.Minute, "block 105", func() error {
		n, err := blockNumber(nw.nodes[0].client)
		if err == nil && n < 105 {
			err = fmt.Errorf("at block %d", n)
		}
		return err
	})
	eventually(t, 5*time.Minute, "the term 0 settled", func() error {
		var pruned uint64
		if err := nw.nodes[0].client.Call(&pruned, "zbft_getPrunedTerms"); err != nil {
			return err
		}
		if pruned < 1 {
			return fmt.Errorf("not settled yet")
		}
		return nil
	})
	// the silent staker owes 5% of a seat; the honest ones have the same reward and no debt
	require.Equal(t, hexutil.EncodeBig(big.NewInt(seatSize/20)), staker(silent)["debtSilent"], "the penalty of the silent key")
	require.Equal(t, "0x0", staker(silent)["keyReward"])
	reward := big0x(staker(0)["keyReward"])
	require.Equal(t, 1, reward.Sign(), "an active key is paid")
	for i := 1; i < silent; i++ {
		require.Equal(t, reward, big0x(staker(i)["keyReward"]), "the same reward for each active key")
		require.Equal(t, "0x0", staker(i)["debtSilent"])
	}
	// the pool of the term is shared: 3 rewards and the dust (less than 3 wei) go to the pool of the next term
	require.NoError(t, nw.nodes[0].client.Call(&pool, "zbft_getRewardPool", 0))
	require.Equal(t, "0x0", pool["pool"])
	// the coin is where the counters say: the account holds the seats, the pool of the reporters, the rewards of the three active keys and
	// the pool of the next term (the dust); nothing else
	var pool1 map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&pool1, "zbft_getRewardPool", 1))
	require.Less(t, big0x(pool1["pool"]).Int64(), int64(3), "the dust of a division by three active keys")
	total := new(big.Int).Add(new(big.Int).Mul(big.NewInt(4), big.NewInt(seatSize)), big0x(staker(0)["pool"]))
	total.Add(total, big0x(pool1["pool"]))
	total.Add(total, new(big.Int).Mul(big.NewInt(3), reward))
	require.Equal(t, total, balance(), "the coin only moved")
	// an active staker claims its reward
	sendAndWaitStatus(t, honest, 0, map[string]interface{}{
		"from": nw.nodes[0].address, "to": params.ZBFTStakingAddress, "data": hexutil.Encode([]byte{vm.StakingOpClaim}), "gas": "0x7a120", "gasPrice": "0x3b9aca00",
	}, 1)
	require.Equal(t, "0x0", staker(0)["keyReward"], "paid")
	t.Logf("reward of an active key: %s", reward)
}

// On a chain which sets the fees aside the reporter of an equivocation is paid from the fee pool of the term of the guilty key, at once and
// as much as the pool holds (the pool here is far below the share of the penalty), and the whole penalty stays a debt to be burned.
func TestZBFTReporterIsPaidFromTheFees(t *testing.T) {
	nw, terms := startTermNetworkWith(t, 90, false, func(nw *network) {
		nw.zbftExtra = map[string]interface{}{"reward-share-bps": 5000}
	})
	big0x := func(v interface{}) *big.Int {
		x, ok := new(big.Int).SetString(v.(string)[2:], 16)
		require.True(t, ok)
		return x
	}
	waitForBlock(t, nw.nodes, 8)
	for i := 0; i < 3; i++ {
		sendAndWaitStatus(t, nw.nodes, 0, map[string]interface{}{
			"from": nw.nodes[0].address, "to": nw.nodes[1].address, "value": "0x1", "gas": "0x5208", "gasPrice": "0x3b9aca00",
		}, 1)
	}
	accused, reporter := 1, 0
	seal := crypto.PubkeyToAddress(terms[accused].seal.PublicKey)
	var head hexutil.Uint64
	require.NoError(t, nw.nodes[0].client.Call(&head, "eth_blockNumber"))
	height := uint64(head) - 1
	statement := func(value common.Hash) staking.Statement {
		in := message.VoteSignatureInput(height, 0, message.PrevoteCode, value)
		return staking.Statement{Code: message.PrevoteCode, Height: height, Round: 0, Value: value, Sig: nw.nodes[accused].blsKey.Sign(in[:]).Marshal()}
	}
	raw, err := staking.EncodeEvidence(staking.EvidenceFor(seal, statement(common.Hash{1}), statement(common.Hash{2})))
	require.NoError(t, err)

	var pool map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&pool, "zbft_getRewardPool", 0))
	before := big0x(pool["pool"])
	require.Equal(t, 1, before.Sign(), "fees are set aside")
	sendAndWaitStatus(t, nw.nodes, reporter, map[string]interface{}{
		"from": nw.nodes[reporter].address, "to": params.ZBFTStakingAddress, "data": hexutil.Encode(append([]byte{vm.StakingOpEvidence}, raw...)), "gas": "0x100000", "gasPrice": "0x3b9aca00",
	}, 1)

	penalty := new(big.Int).Div(big.NewInt(seatSize), big.NewInt(10))
	share := new(big.Int).Div(penalty, big.NewInt(10))
	require.Equal(t, -1, before.Cmp(share), "the pool is far below the share: the reward is the pool")
	var info map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[accused].address))
	require.Equal(t, hexutil.EncodeBig(penalty), info["debtEquivocation"])
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[reporter].address))
	got := big0x(info["reward"])
	// the report is in a block: the fees of the blocks since the read are in the pool as well, so the reward is at least what was there
	require.NotEqual(t, -1, got.Cmp(before), "the reporter is paid what the pool held")
	require.Equal(t, -1, got.Cmp(share), "less than the share: the pool was the limit")
	require.NoError(t, nw.nodes[0].client.Call(&pool, "zbft_getRewardPool", 0))
	// what is in the pool now is the fee share of the report itself (a fee is credited after its transaction ran)
	require.Equal(t, -1, big0x(pool["pool"]).Cmp(new(big.Int).Div(share, big.NewInt(10))), "the pool of the term of the guilty key is taken")
	// paid at once, in full, before any penalty is burned
	sendAndWaitStatus(t, nw.nodes, reporter, map[string]interface{}{
		"from": nw.nodes[reporter].address, "to": params.ZBFTStakingAddress, "data": hexutil.Encode([]byte{vm.StakingOpClaim}), "gas": "0x7a120", "gasPrice": "0x3b9aca00",
	}, 1)
	require.NoError(t, nw.nodes[0].client.Call(&info, "zbft_getStaker", nw.nodes[reporter].address))
	require.Equal(t, "0x0", info["reward"])
	t.Logf("the reporter was paid %s of a share of %s", got, share)
}

// The oracle: four stakers vote prices with commit and reveal through the staking account, the block makes the prices at the end of each
// round (a median by seats, outliers out and fined), a contract call reads the price, and the voters are paid from the pool of the term
// by their scores at its settlement.
func TestZBFTOracle(t *testing.T) {
	const period = 10
	nw, terms := startTermNetworkWith(t, 90, false, func(nw *network) {
		nw.zbftExtra = map[string]interface{}{
			"reward-share-bps": 5000, "unbonding-period": 40,
			"oracle": map[string]interface{}{"symbols": []string{"AAA-USD", "BBB-USD"}, "vote-period": period, "share-bps": 2000},
		}
	})
	nodes := nw.nodes
	big0x := func(v interface{}) *big.Int {
		x, ok := new(big.Int).SetString(v.(string)[2:], 16)
		require.True(t, ok)
		return x
	}
	head := func() uint64 {
		var h hexutil.Uint64
		require.NoError(t, nodes[0].client.Call(&h, "eth_blockNumber"))
		return uint64(h)
	}
	waitForBlock(t, nodes, 3)
	// every staker registers its key for the term 1 (the freeze closes the registration 60 blocks before it): the chain goes on after block 90
	for i := range nodes {
		registerKeys(t, nw, i, 1, terms[i].next, 1)
	}

	// the voters 0 to 2 say 100 and 50; the voter 3 says 300 and 50: an outlier for the first symbol, and so out of the second
	price := func(i int) []staking.Report {
		a := int64(100)
		if i == 3 {
			a = 300
		}
		return []staking.Report{{Price: big.NewInt(a), Confidence: 100}, {Price: big.NewInt(50), Confidence: 100}}
	}
	type voter struct {
		pending []staking.Report
		salt    common.Hash
	}
	voters := make([]voter, len(nodes))
	vote := func(round uint64) {
		t.Helper()
		// the four votes are sent at once, then the receipts are read: sent one by one they could cross the end of the round
		hashes := make([]common.Hash, len(nodes))
		for i, n := range nodes {
			salt := common.BigToHash(big.NewInt(int64(1000*round) + int64(i)))
			next := price(i)
			commit := staking.OracleCommit(big.NewInt(chainID), n.address, salt, next)
			args := map[string]interface{}{
				"from": n.address, "to": params.ZBFTStakingAddress, "data": hexutil.Encode(staking.EncodeOracleVote(vm.StakingOpOracleVote, commit, voters[i].salt, voters[i].pending)),
				"gas": "0x30d40", "gasPrice": "0x3b9aca00",
			}
			eventually(t, 60*time.Second, "vote submission", func() error { return n.client.Call(&hashes[i], "eth_sendTransaction", args) })
			voters[i] = voter{pending: next, salt: salt}
		}
		for i := range nodes {
			var rec *txReceipt
			eventually(t, 60*time.Second, fmt.Sprintf("receipt of the vote of %d", i), func() error {
				if err := nodes[0].client.Call(&rec, "eth_getTransactionReceipt", hashes[i]); err != nil {
					return err
				}
				if rec == nil || rec.BlockNumber == nil {
					return fmt.Errorf("not mined yet")
				}
				return nil
			})
			require.Equal(t, hexutil.Uint64(1), rec.Status, "the vote of the voter %d", i)
			require.Equal(t, round, (rec.BlockNumber.ToInt().Uint64()-1)/period+1, "the vote of the voter %d is in the round %d", i, round)
		}
	}
	// three rounds, each voted at the start of the round
	var first uint64
	for r := 0; r < 3; r++ {
		eventually(t, 90*time.Second, "the start of a round", func() error {
			if m := head() % period; m != 1 && m != 2 {
				return fmt.Errorf("head %d", head())
			}
			return nil
		})
		round := head()/period + 1
		if r == 0 {
			first = round
		}
		vote(round)
	}
	last := first + 2
	waitForBlock(t, nodes, last*period+1)

	var info map[string]interface{}
	require.NoError(t, nodes[0].client.Call(&info, "zbft_getOracle"))
	require.Equal(t, float64(last), info["closedRound"], "the last round is closed")
	for symbol, want := range map[string]int64{"AAA-USD": 100, "BBB-USD": 50} {
		var pi map[string]interface{}
		require.NoError(t, nodes[1].client.Call(&pi, "zbft_getPrice", symbol))
		require.Equal(t, true, pi["success"], symbol)
		require.Equal(t, want, big0x(pi["price"]).Int64(), symbol)
		require.Equal(t, float64(last), pi["round"], symbol)
	}
	// a contract call reads it (eth_call is a call to the staking account with the operation 0x08)
	var out hexutil.Bytes
	require.NoError(t, nodes[2].client.Call(&out, "eth_call", map[string]interface{}{
		"to": params.ZBFTStakingAddress, "data": hexutil.Encode(append([]byte{vm.StakingOpOracleRead, 7}, "AAA-USD"...)),
	}, "latest"))
	require.Equal(t, 128, len(out))
	require.Equal(t, int64(100), new(big.Int).SetBytes(out[32:64]).Int64())
	require.Equal(t, int64(1), new(big.Int).SetBytes(out[96:128]).Int64(), "success")

	// the outlier is fined (10% of a seat each time it was heard), the others are not
	seat := big.NewInt(seatSize)
	var st map[string]interface{}
	require.NoError(t, nodes[0].client.Call(&st, "zbft_getStaker", nodes[3].address))
	fined := big0x(st["debtOracle"])
	tenth := new(big.Int).Div(seat, big.NewInt(10))
	// the reveals of the rounds 2 and 3 were aggregated, and the outlier was fined for each: 10% of its seat (the cap) twice
	require.Equal(t, new(big.Int).Mul(tenth, big.NewInt(2)), fined, "the outlier owes two fines of 10%% of its seat")
	for i := 0; i < 3; i++ {
		require.NoError(t, nodes[0].client.Call(&st, "zbft_getStaker", nodes[i].address))
		require.Equal(t, "0x0", st["debtOracle"], "the honest voter %d", i)
	}
	// the scores: the honest voters have one, the outlier none (they are of the term 0: the term ends with the block 90)
	require.Less(t, head(), uint64(90), "the scores are read before the end of the term")
	var v map[string]interface{}
	require.NoError(t, nodes[0].client.Call(&v, "zbft_getOracleVoter", nodes[3].address))
	require.Equal(t, "0x0", v["score"])
	require.NoError(t, nodes[0].client.Call(&v, "zbft_getOracleVoter", nodes[0].address))
	require.Equal(t, 1, big0x(v["score"]).Sign())

	// the term 0 is settled when its evidence window is closed (90 + 40): the voters are paid from the pool
	eventually(t, 4*time.Minute, "the settlement of the term 0 (block 140)", func() error {
		if h := head(); h < 140 {
			return fmt.Errorf("at block %d", h)
		}
		return nil
	})
	reward := func(i int) *big.Int {
		require.NoError(t, nodes[0].client.Call(&st, "zbft_getStaker", nodes[i].address))
		return big0x(st["keyReward"])
	}
	for i := 1; i < 3; i++ {
		require.Equal(t, reward(0), reward(i), "the same pay for the same score")
	}
	require.Equal(t, 1, reward(0).Cmp(reward(3)), "the honest voters earned more than the outlier: %s against %s", reward(0), reward(3))
	require.Equal(t, 1, reward(3).Sign(), "the keys of the outlier were active")
	require.NoError(t, nodes[0].client.Call(&v, "zbft_getOracleVoter", nodes[0].address))
	t.Logf("closed round %d, voter 0 earned %s, the outlier %s and owes %s", last, reward(0), reward(3), fined)
	checkZBFTChain(t, nodes, 100)
}
