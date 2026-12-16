//go:build linux
// +build linux

package e2e

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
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
	"go-smilo/src/blockchain/smilobft/params"
)

// A stage B chain (docs/zbft-stage-b.md) on real processes: the seats are seven notes of the genesis, four with a key of the term 0 (the
// four validators). Nobody registers a key for the term 1 (a registration is a transaction with a zero knowledge proof: the live test of
// a registration is task 9), so the rotation to the term 1 is refused and the chain stops at the last block of the term 0, until the
// operators agree on a recovery fork which names the keys of the term 1.
const (
	stageBTermLength = 120 // epochs of 30, a registration closes 60 blocks before the term, the evidence window of a term is 10 blocks
	stageBSettle     = 20  // settle-blocks: U 10 + S 20 + F 60 + a quarter of the term 30 = 120
)

type stageBNode struct {
	termNode
	commit common.Hash // the note of the genesis which holds the term 0 key of the node
}

func stageBKeyBlob(t *testing.T, name string) hexutil.Bytes {
	raw, err := os.ReadFile(filepath.Join("..", "zbft", "stageb", "testdata", name+".json"))
	require.NoError(t, err)
	var f struct {
		Alpha, Beta, Gamma, Delta string
		K                         []string
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	var blob []byte
	for _, s := range append([]string{f.Alpha, f.Beta, f.Gamma, f.Delta}, f.K...) {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		blob = append(blob, b...)
	}
	return blob
}

// startStageBNetwork starts four validators on a stage B genesis with seven notes (the four of the nodes carry their term 0 key). Each node
// has the keys of the term 1 in its key file too: they are named by a fork, and the node takes them when the term 1 starts.
func startStageBNetwork(t *testing.T) (*network, []stageBNode) {
	nw := newNetwork(t)
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: zbftEpochPeriod, Transport: "engine", TermLength: stageBTermLength, TermFreeze: 60,
		UnbondingPeriod: zbftUnbondingPeriod, SeatSize: big.NewInt(seatSize), RewardShareBps: 10000, MinSample: 8}
	b := &params.ZBFTStageB{RelayFee: big.NewInt(1000), SeatFloorBps: 8000, RegMargin: 10, SettleBlocks: stageBSettle}
	b.Keys = params.ZBFTStageBKeys{Register: stageBKeyBlob(t, "register"), Deposit: stageBKeyBlob(t, "deposit"), Exit: stageBKeyBlob(t, "exit"),
		Bond: stageBKeyBlob(t, "bond"), Unshield: stageBKeyBlob(t, "unshield")}
	nodes := make([]stageBNode, len(nw.nodes))
	alloc := map[string]interface{}{}
	for i := 0; i < 7; i++ {
		note := params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()}
		if i < len(nw.nodes) {
			n := nw.nodes[i]
			seal, err := crypto.GenerateKey()
			require.NoError(t, err)
			keyFile := filepath.Join(nw.dir, fmt.Sprintf("seal%d", i))
			require.NoError(t, crypto.SaveECDSA(keyFile, seal))
			nextSeal, err := crypto.GenerateKey()
			require.NoError(t, err)
			nextBLS, err := blst.RandKey()
			require.NoError(t, err)
			keysFile := filepath.Join(nw.dir, fmt.Sprintf("keys%d.json", i))
			writeJSON(t, keysFile, []map[string]interface{}{{
				"term": 1, "seal": hexutil.Encode(crypto.FromECDSA(nextSeal)), "bls": hexutil.Encode(nextBLS.Marshal()),
			}})
			nodes[i] = stageBNode{termNode: termNode{seal: seal, keyFile: keyFile, keysFile: keysFile, nextSeal: nextSeal, nextBLS: nextBLS}, commit: common.BytesToHash(note.Commit)}
			sealAddr, bls := crypto.PubkeyToAddress(seal.PublicKey), n.blsKey.PublicKey().Marshal()
			msg := staking.AnonKeyMessage(big.NewInt(chainID), 0, sealAddr, bls, common.Hash{}, nodes[i].commit, common.Address{})
			note.Key = &params.ZBFTStageBKey{Seal: sealAddr, BLS: bls, POP: n.blsKey.POPProof(msg).Marshal()}
			alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
		}
		b.Notes = append(b.Notes, note)
	}
	z.StageB = b
	require.NoError(t, z.Check())
	raw, err := json.Marshal(z)
	require.NoError(t, err)
	var zbftConfig map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &zbftConfig))
	genesis := filepath.Join(nw.dir, "genesis.json")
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
		return []string{"--zbft.sealkey", nodes[i].keyFile, "--zbft.keys", nodes[i].keysFile}
	}
	nw.startValidators(genesis, "eth,net,web3,personal,zbft,zbftadmin,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		}
	}
	return nw, nodes
}

type rotationInfo struct {
	State string `json:"state"`
	Keys  uint64 `json:"keys"`
	Named uint64 `json:"named"`
}

func rotationOf(t *testing.T, n *node, term uint64) rotationInfo {
	var info rotationInfo
	require.NoError(t, n.client.Call(&info, "zbft_getRotation", term))
	return info
}

func headerAt(t *testing.T, n *node, number uint64) *types.Header {
	var raw json.RawMessage
	require.NoError(t, n.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
	var h types.Header
	require.NoError(t, json.Unmarshal(raw, &h))
	return &h
}

// waitFor is waitForBlock for a height further than a wait of 90 seconds can reach: it waits in steps.
func waitFor(t *testing.T, nodes []*node, height uint64) {
	t.Helper()
	for step := uint64(40); ; step += 40 {
		if step > height {
			step = height
		}
		waitForBlock(t, nodes, step)
		if step == height {
			return
		}
	}
}

// The head of every node is the same and does not move for `wait`.
func requireStopped(t *testing.T, nodes []*node, at uint64, wait time.Duration) {
	t.Helper()
	for round := 0; round < 2; round++ {
		for i, n := range nodes {
			head, err := blockNumber(n.client)
			require.NoError(t, err)
			require.Equal(t, at, head, "node %d: the chain is stopped at the block %d", i, at)
		}
		time.Sleep(wait / 2)
	}
}

func sealersOf(t *testing.T, n *node, from, to uint64) map[common.Address]bool {
	out := map[common.Address]bool{}
	for number := from; number <= to; number++ {
		signer, err := types.ECRecover(headerAt(t, n, number))
		require.NoError(t, err)
		out[signer] = true
	}
	return out
}

// A stage B chain runs its term 0 (the committee is the four keys of the notes of the genesis, the beacon reveals, the rotation is
// decided at the close of the registration) and when nobody registered a key for the term 1 the rotation is refused: the chain does not
// go on with the keys of a term which is over, it stops at the last block of the term, on every node, and stays there.
// A node of a stage B chain refuses a transaction which holds an anonymous operation that cannot be in a block (docs/zbft-stage-b.md, the
// carrier), at the door: through the real pool of a real process, with the answer of the rule. Each call is sent once with its gas given, so no
// estimation goes before it. The chain goes on (the caller waits for the next heights).
func requireJunkAnonymousOperationsRefused(t *testing.T, n *node) {
	t.Helper()
	send := func(data []byte, value string) error {
		var hash common.Hash
		return n.client.Call(&hash, "eth_sendTransaction", map[string]interface{}{
			"from": n.address.Hex(), "to": staking.Address.Hex(), "gas": hexutil.EncodeUint64(3_000_000), "gasPrice": "0x0", "value": value, "data": hexutil.Encode(data),
		})
	}
	// an unshield: the nullifier, the change, a root, an amount, an address and a proof of zeros (no proof which verifies, and no state which holds)
	body := append([]byte{0x14}, common.BigToHash(big.NewInt(1)).Bytes()...)
	body = append(body, common.BigToHash(big.NewInt(2)).Bytes()...)
	body = append(body, common.Hash{}.Bytes()...)
	body = append(body, common.BigToHash(big.NewInt(1)).Bytes()...)
	body = append(body, common.HexToAddress("0xcafe").Bytes()...)
	body = append(body, make([]byte, 256)...)

	err := send(body[:len(body)-1], "0x0")
	require.Error(t, err, "a calldata which does not decode")
	require.Contains(t, err.Error(), "malformed anonymous operation")
	err = send(body, "0x1")
	require.Error(t, err, "a coin with an anonymous operation")
	require.Contains(t, err.Error(), "malformed anonymous operation")
	err = send(body, "0x0")
	require.Error(t, err, "a proof which does not verify")
	require.Contains(t, err.Error(), "anonymous operation")
}

func TestZBFTStageBStopsWhenNobodyRegisters(t *testing.T) {
	nw, nodes := startStageBNetwork(t)
	require.Equal(t, "undecided", rotationOf(t, nw.nodes[0], 1).State)
	require.Equal(t, "accepted", rotationOf(t, nw.nodes[0], 0).State)
	waitFor(t, nw.nodes, 70)
	requireJunkAnonymousOperationsRefused(t, nw.nodes[0])
	// the registration closed at the block 61: the decision was taken at the block 60, from zero keys of seven live seats
	for i, n := range nw.nodes {
		info := rotationOf(t, n, 1)
		require.Equal(t, rotationInfo{State: "refused"}, info, "node %d", i)
	}
	// the term 0 is made by its four keys
	keys := map[common.Address]bool{}
	for _, nd := range nodes {
		keys[crypto.PubkeyToAddress(nd.seal.PublicKey)] = true
	}
	for signer := range sealersOf(t, nw.nodes[0], 1, 60) {
		require.True(t, keys[signer], "a block of the term 0 is signed by %s, which is no key of the genesis", signer.Hex())
	}
	// the beacon works on the chain: members of the epoch 0 revealed (the reveals are in the headers of the epoch, the state keeps them until
	// the seed is made), and the seeds of the epochs two ahead are made from them
	revealed := map[uint64]bool{}
	for number := uint64(1); number <= 30; number++ {
		if r := headerAt(t, nw.nodes[0], number).Reveal; r != nil {
			require.Len(t, r.Sig, 96, "the reveal of block %d is a BLS signature", number)
			revealed[r.Index] = true
		}
	}
	require.NotEmpty(t, revealed, "at least one member of the epoch 0 revealed in its blocks")
	var beacon struct{ Known bool }
	require.NoError(t, nw.nodes[0].client.Call(&beacon, "zbft_getBeacon", 2))
	require.True(t, beacon.Known, "the seed of the epoch 2 is known (made at the end of the epoch 0 from the reveals)")
	var seed1, seed2 struct{ Seed common.Hash }
	require.NoError(t, nw.nodes[0].client.Call(&seed1, "zbft_getBeacon", 1))
	require.NoError(t, nw.nodes[0].client.Call(&seed2, "zbft_getBeacon", 2))
	require.NotEqual(t, seed1.Seed, seed2.Seed, "the seed of the epoch 2 is not the one of the genesis")

	// the last block of the term 0 is 119: the block 120 ends the term, and its committee (the keys of the term 1) does not exist
	last := uint64(stageBTermLength - 1)
	waitFor(t, nw.nodes, last)
	requireStopped(t, nw.nodes, last, 20*time.Second)
	// all nodes have the same chain up to there
	ref := headerAt(t, nw.nodes[0], last).Hash()
	for i, n := range nw.nodes[1:] {
		require.Equal(t, ref, headerAt(t, n, last).Hash(), "node %d", i+1)
	}
}

// The recovery of the stop: the operators put a fork in the config at the block of the stop. Its members are the committee of that block (the
// old keys, alive) and its keys are the keys of the term 1: the chain goes on with them, settles the term 0 (the verdict list), runs the
// term 1, stops again at its end (nobody registered for the term 2), and a node which syncs from the genesis through the fork gets the
// same chain.
func TestZBFTStageBRecoveryAfterTheStop(t *testing.T) {
	nw, nodes := startStageBNetwork(t)
	last := uint64(stageBTermLength - 1)
	waitFor(t, nw.nodes, last)
	requireStopped(t, nw.nodes, last, 10*time.Second)
	fork := last + 1

	var genesis map[string]interface{}
	raw, err := os.ReadFile(filepath.Join(nw.dir, "genesis.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &genesis))
	var members, keys []map[string]interface{}
	for i, nd := range nodes {
		members = append(members, map[string]interface{}{
			"address": crypto.PubkeyToAddress(nd.seal.PublicKey).Hex(), "consensusKey": hexutil.Encode(nw.nodes[i].blsKey.PublicKey().Marshal()),
		})
		keys = append(keys, map[string]interface{}{
			"address": crypto.PubkeyToAddress(nd.nextSeal.PublicKey).Hex(), "consensusKey": hexutil.Encode(nd.nextBLS.PublicKey().Marshal()),
		})
	}
	genesis["config"].(map[string]interface{})["zbft"].(map[string]interface{})["recovery-forks"] = []map[string]interface{}{{
		"block": fork, "members": members, "keys": keys,
	}}
	recovered := filepath.Join(nw.dir, "genesis-recovery.json")
	writeJSON(t, recovered, genesis)
	restartAllGeth(t, nw, recovered)

	// past the fork block: the rotation is accepted with the four named keys, and the blocks of the term 1 are signed by them
	waitFor(t, nw.nodes, fork+20)
	for i, n := range nw.nodes {
		require.Equal(t, rotationInfo{State: "accepted", Keys: 4, Named: 4}, rotationOf(t, n, 1), "node %d", i)
	}
	oldKeys, newKeys := map[common.Address]bool{}, map[common.Address]bool{}
	for _, nd := range nodes {
		oldKeys[crypto.PubkeyToAddress(nd.seal.PublicKey)] = true
		newKeys[crypto.PubkeyToAddress(nd.nextSeal.PublicKey)] = true
	}
	for signer := range sealersOf(t, nw.nodes[0], fork, fork) {
		require.True(t, oldKeys[signer], "the block of the fork is made by the committee of the fork (the members)")
	}
	for signer := range sealersOf(t, nw.nodes[0], fork+1, fork+20) {
		require.True(t, newKeys[signer], "a block of the term 1 is signed by %s, which is no key the fork named", signer.Hex())
	}
	// the settlement of the term 0 ran through finalizeNative on every node: its evidence window closed at the block 130, the list is
	// written at 131, and every node agrees on the state (the headers hold its root)
	waitFor(t, nw.nodes, 140)
	for i, n := range nw.nodes {
		var judged uint64
		require.NoError(t, n.client.Call(&judged, "zbft_getJudgedCount"))
		require.Equal(t, uint64(1), judged, "node %d: the verdict list of the term 0 is closed", i)
	}
	requireWalletReader(t, nw.nodes, 140)
	ref := headerAt(t, nw.nodes[0], 140)
	for i, n := range nw.nodes[1:] {
		h := headerAt(t, n, 140)
		require.Equal(t, ref.Hash(), h.Hash(), "node %d", i+1)
		require.Equal(t, ref.Root, h.Root, "node %d", i+1)
	}

	// the term 1 ends at 240: nobody registered for the term 2, so the chain stops at 239 again
	end := uint64(2*stageBTermLength - 1)
	waitFor(t, nw.nodes, end)
	requireStopped(t, nw.nodes, end, 10*time.Second)
	require.Equal(t, "refused", rotationOf(t, nw.nodes[0], 2).State)

	// a node which syncs from the genesis, through the stop of the term 0 which the fork lifted, has the same chain and the same state
	late := startRelay(t, nw, recovered, "late")
	var added bool
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[0])))
	waitFor(t, []*node{late}, end)
	want, got := headerAt(t, nw.nodes[0], end), headerAt(t, late, end)
	require.Equal(t, want.Hash(), got.Hash(), "the node which synced has the chain")
	require.Equal(t, want.Root, got.Root, "and the state")
}

// requireWalletReader: the reader of stage B for wallets, through the RPC of every node, at the block `height` (named by its number, so every
// node answers from the same block): the same answers everywhere, the numbers agree with each other and with the other methods, the
// records of the list which is closed are the keys of the term 0, and a page too large is refused.
func requireWalletReader(t *testing.T, nodes []*node, height uint64) {
	t.Helper()
	at := hexutil.EncodeUint64(height)
	type page struct {
		BlockNumber hexutil.Uint64 `json:"blockNumber"`
		BlockHash   common.Hash    `json:"blockHash"`
		JudgedCount hexutil.Uint64 `json:"judgedCount"`
		VerdictAcc  common.Hash    `json:"verdictAcc"`
		Count       hexutil.Uint64 `json:"count"`
		Complete    bool           `json:"complete"`
		Root        *common.Hash   `json:"root"`
		Records     []struct {
			Index   hexutil.Uint64 `json:"index"`
			KeyHash common.Hash    `json:"keyHash"`
			Reward  *hexutil.Big   `json:"reward"`
			Rate    hexutil.Uint64 `json:"rate"`
		} `json:"records"`
		Roots []common.Hash `json:"roots"`
	}
	var ref string
	for i, n := range nodes {
		var info map[string]interface{}
		require.NoError(t, n.client.Call(&info, "zbft_getStageB", at))
		require.Equal(t, at, info["blockNumber"], "node %d", i)
		// the genesis block is a block which can be named (the number 0 is not "no block")
		var genesisInfo map[string]interface{}
		require.NoError(t, n.client.Call(&genesisInfo, "zbft_getStageB", "0x0"), "node %d", i)
		require.Equal(t, "0x0", genesisInfo["blockNumber"], "node %d", i)
		require.Equal(t, "0x0", genesisInfo["judgedCount"], "node %d", i)
		require.Equal(t, info["noteCount"], info["genesisNoteCount"], "node %d: no deposit was made, every note is a genesis note", i)
		require.Equal(t, "0x1", info["judgedCount"], "node %d", i)
		require.Equal(t, "0x2", info["registration"].(map[string]interface{})["term"], "node %d: the block 141 is in the term 1, the registration is for the term 2", i)
		// the same answer from every node, byte for byte
		raw, err := json.Marshal(info)
		require.NoError(t, err)
		if i == 0 {
			ref = string(raw)
		}
		require.JSONEq(t, ref, string(raw), "node %d answers as node 0", i)

		var known bool
		require.NoError(t, n.client.Call(&known, "zbft_isKnownNoteRoot", info["noteRoot"], at))
		require.True(t, known, "node %d: the root of the genesis is sealed", i)
		var other bool
		require.NoError(t, n.client.Call(&other, "zbft_isKnownNoteRoot", common.HexToHash("0x1234"), at))
		require.False(t, other)

		var genesis struct {
			Notes []common.Hash `json:"notes"`
		}
		require.NoError(t, n.client.Call(&genesis, "zbft_getGenesisNotes"))
		require.Equal(t, info["genesisNoteCount"], hexutil.EncodeUint64(uint64(len(genesis.Notes))), "node %d", i)

		var rec, roots page
		require.NoError(t, n.client.Call(&rec, "zbft_getVerdictRecords", 0, 0, 256, at))
		require.True(t, rec.Complete, "node %d: the list of the term 0 is closed", i)
		require.NotNil(t, rec.Root)
		require.Equal(t, uint64(len(rec.Records)), uint64(rec.Count), "node %d: the page holds every key", i)
		require.NotZero(t, len(rec.Records))
		for j, r := range rec.Records {
			require.Equal(t, uint64(j), uint64(r.Index))
			require.NotEqual(t, common.Hash{}, r.KeyHash)
		}
		require.Equal(t, uint64(height), uint64(rec.BlockNumber))
		require.NoError(t, n.client.Call(&roots, "zbft_getVerdictRoots", 0, 10, at))
		require.Equal(t, []common.Hash{*rec.Root}, roots.Roots, "node %d: the accumulator holds the root of the list", i)
		require.Equal(t, rec.VerdictAcc, roots.VerdictAcc)
		require.Equal(t, rec.BlockHash, roots.BlockHash)
		var none page
		require.NoError(t, n.client.Call(&none, "zbft_getVerdictRecords", 1, 0, 10, at))
		require.Empty(t, none.Records, "the term 1 has no list yet")
		require.False(t, none.Complete)
		require.Nil(t, none.Root)
		require.Error(t, n.client.Call(&none, "zbft_getVerdictRecords", 0, 0, 257, at), "a page of more than 256 is refused")
		require.Error(t, n.client.Call(&roots, "zbft_getVerdictRoots", 0, 257, at))
		require.Error(t, n.client.Call(&none, "zbft_getVerdictRecords", 70000, 0, 1, at), "a term past the accumulator")
	}
}
