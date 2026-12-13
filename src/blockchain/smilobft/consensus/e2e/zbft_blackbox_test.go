//go:build linux
// +build linux

package e2e

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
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

// startZBFT starts the validators of a ZBFT network on real processes: the committee is the one of the genesis, the nodes
// find each other through the consensus network (ACN) and the enodes of the genesis, and peer on the eth network too.
func startZBFT(t *testing.T) *network {
	return startZBFTWith(t, "")
}

// startZBFTWith starts the network with a transport of the consensus messages: "" or "acn" (the consensus network) or "engine" (the
// engine channel of the eth protocol).
func startZBFTWith(t *testing.T, transport string) *network {
	nw := newNetwork(t)
	nw.startValidators(writeZBFTGenesisWith(t, nw.dir, nw.nodes, transport), "eth,net,web3,personal,zbft,admin")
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
		// the enode has the endpoint of the consensus network (acn) too
		url := enode.AppendConsensusEndpoint("127.0.0.1", fmt.Sprint(n.acnPort),
			enode.NewV4(&n.key.PublicKey, net.ParseIP("127.0.0.1"), n.p2pPort, n.p2pPort).URLv4())
		key := n.blsKey.PublicKey().Marshal()
		if transport == "engine" {
			url = "" // the chain keeps no enode: the consensus messages travel on the engine channel
		}
		stakers = append(stakers, map[string]interface{}{
			"address": n.address.Hex(), "seats": 1, "consensusKey": hexutil.Encode(key), "enode": url,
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
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	ports := freePorts(t, 2)
	n := &node{dir: filepath.Join(nw.dir, name), key: key, address: crypto.PubkeyToAddress(key.PublicKey), p2pPort: ports[0], rpcPort: ports[1]}
	require.NoError(t, os.MkdirAll(n.dir, 0700))
	require.NoError(t, ioutil.WriteFile(filepath.Join(n.dir, "nodekey"), []byte(fmt.Sprintf("%x", crypto.FromECDSA(key))), 0600))
	run(t, nw.root, nw.geth, "--datadir", n.dir, "init", genesis)
	args := []string{"--datadir", n.dir, "--nodekey", filepath.Join(n.dir, "nodekey"), "--networkid", fmt.Sprint(chainID),
		"--port", fmt.Sprint(n.p2pPort), "--nat", "none", "--nodiscover",
		"--rpc", "--rpcaddr", "127.0.0.1", "--rpcport", fmt.Sprint(n.rpcPort), "--rpcapi", "eth,net,web3,admin",
		"--ipcdisable", "--nousb", "--syncmode", "full"}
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
	nw.startValidators(genesis, "eth,net,web3,personal,zbft,admin")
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

// A chain with terms: each node votes and proposes with a term key (a seal key and a BLS key made for it) which is not its node key and
// not the address of its staker; the committee is made of the term keys; the fees go to the staker. The chain runs, every proposer is a
// term key, the coinbase of a block is the staker of the key which proposed it, and the registration of the keys of the next term is
// accepted or refused by the proofs.
func TestZBFTTermKeys(t *testing.T) {
	nw := newNetwork(t)
	type termNode struct {
		seal    *ecdsa.PrivateKey
		keyFile string
	}
	terms := make([]termNode, len(nw.nodes))
	stakers := []map[string]interface{}{}
	alloc := map[string]interface{}{}
	for i, n := range nw.nodes {
		seal, err := crypto.GenerateKey()
		require.NoError(t, err)
		keyFile := filepath.Join(nw.dir, fmt.Sprintf("seal%d", i))
		require.NoError(t, crypto.SaveECDSA(keyFile, seal))
		terms[i] = termNode{seal: seal, keyFile: keyFile}
		sealAddr := crypto.PubkeyToAddress(seal.PublicKey)
		termBLS := n.blsKey.PublicKey().Marshal() // the BLS key of the node is the BLS key of its term key
		msg := staking.TermKeyMessage(big.NewInt(chainID), 0, n.address, sealAddr, termBLS)
		sealSig, err := crypto.Sign(crypto.Keccak256(msg), seal)
		require.NoError(t, err)
		// the key which the staker bonded with is another one: a BLS key is used once
		stakerKey, err := blst.RandKey()
		require.NoError(t, err)
		sk := stakerKey.PublicKey().Marshal()
		stakers = append(stakers, map[string]interface{}{
			"address": n.address.Hex(), "seats": 1, "consensusKey": hexutil.Encode(sk),
			"pop": hexutil.Encode(stakerKey.POPProof(staking.POPMessage(big.NewInt(chainID), n.address, sk)).Marshal()),
			"termKeys": []map[string]interface{}{{
				"seal": sealAddr.Hex(), "bls": hexutil.Encode(termBLS), "pop": hexutil.Encode(n.blsKey.POPProof(msg).Marshal()), "sealSig": hexutil.Encode(sealSig),
			}},
		})
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	genesis := filepath.Join(nw.dir, "genesis.json")
	writeJSON(t, genesis, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": false,
			"zbft": map[string]interface{}{
				"block-period": 1, "epoch-period": zbftEpochPeriod, "seat-size": seatSize, "unbonding-period": zbftUnbondingPeriod,
				"transport": "engine", "term-length": 3000, "term-freeze": 60, "stakers": stakers,
			},
		},
		"difficulty": "0x1", "gasLimit": "0x20000000", "alloc": alloc,
	})
	nw.nodeArgs = func(i int, n *node) []string {
		return []string{"--zbft.sealkey", terms[i].keyFile, "--zbft.payout", n.address.Hex()}
	}
	nw.startValidators(genesis, "eth,net,web3,personal,zbft,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		}
	}
	waitForBlock(t, nw.nodes, 40) // past the first epoch boundary: the committee of the keys is read from the state
	sealOf := map[common.Address]common.Address{}
	for i, n := range nw.nodes {
		sealOf[crypto.PubkeyToAddress(terms[i].seal.PublicKey)] = n.address // seal address -> staker
	}
	for number := int64(1); number <= 40; number++ {
		var block struct {
			Miner common.Address `json:"miner"`
		}
		require.NoError(t, nw.nodes[0].client.Call(&block, "eth_getBlockByNumber", hexutil.EncodeUint64(uint64(number)), false))
		// the miner (coinbase) of a block is the staker of a term key: not a seal address, not a node key which is not a staker
		isStaker := false
		for _, n := range nw.nodes {
			if n.address == block.Miner {
				isStaker = true
			}
		}
		require.True(t, isStaker, "block %d: the coinbase %s is not a staker", number, block.Miner.Hex())
	}
	// the proposer of a block signs with its seal key: the recovered signer is one of the seal addresses, and the coinbase is its staker
	var raw json.RawMessage
	require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", "0x5", false))
	var header types.Header
	require.NoError(t, json.Unmarshal(raw, &header))
	signer, err := types.ECRecover(&header)
	require.NoError(t, err)
	staker, ok := sealOf[signer]
	require.True(t, ok, "block 5 is signed by %s which is not a term key of the genesis", signer.Hex())
	require.Equal(t, staker, header.Coinbase)
	require.NotEqual(t, signer, header.Coinbase, "the term key is not the staker")
}
