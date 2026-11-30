//go:build linux
// +build linux

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/consensus/sport/fullnode"
	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// A Sport network with the lottery speaker policy produces blocks, whose
// proposers are the winners of the draws, and processes transactions.
func TestSportLottery(t *testing.T) {
	nw := newNetwork(t)
	defer nw.stop()
	nw.startValidators(writeSportGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,smilobft,sport,admin")
	nodes := nw.nodes

	// Sport nodes don't find each other without discovery
	for i, n := range nodes {
		for _, other := range nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}

	const blocks = 24
	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	waitForBlock(t, nodes, blocks)
	checkDraws(t, nodes, blocks)
}

// checkDraws verifies each block's lottery proof, and that its proposer won a
// draw from the randomness of the parent block.
func checkDraws(t *testing.T, nodes []*node, blocks int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := ethclient.NewClient(nodes[0].client)

	addresses := make([]common.Address, len(nodes))
	for i, n := range nodes {
		addresses[i] = n.address
	}
	set := fullnode.NewFullnodeSet(addresses, sport.Lottery)

	parent, err := client.HeaderByNumber(ctx, big.NewInt(0))
	require.NoError(t, err)
	seed := parent.Hash().Bytes()

	proposers := map[common.Address]int{}
	firstRound := 0
	for number := int64(1); number <= blocks; number++ {
		header, err := client.HeaderByNumber(ctx, big.NewInt(number))
		require.NoError(t, err)
		extra, err := types.ExtractSportExtra(header)
		require.NoError(t, err)

		sealHash, err := rlp.EncodeToBytes(types.SportFilteredHeader(header, false))
		require.NoError(t, err)
		key, err := crypto.SigToPub(crypto.Keccak256(crypto.Keccak256(sealHash)), extra.Seal)
		require.NoError(t, err)
		proposer := crypto.PubkeyToAddress(*key)
		proposers[proposer]++

		var n [8]byte
		big.NewInt(number).FillBytes(n[:])
		input := append(append([]byte("smilo-sport-lottery"), seed...), n[:]...)
		output, err := vrf.Verify(key, input, extra.LotteryProof)
		require.NoError(t, err, "lottery proof of block %d", number)

		set.SetSeed(seed)
		set.CalcSpeaker(common.Address{}, 0)
		if set.GetSpeaker().Address() == proposer {
			firstRound++
		}
		seed = output
	}

	t.Logf("blocks per proposer: %v, %d of %d by the winner of the first round", proposers, firstRound, blocks)
	require.True(t, len(proposers) >= 3, "only %d validators proposed", len(proposers))
	// a few rounds may time out while the network settles
	require.True(t, firstRound >= int(blocks)*2/3, "only %d blocks went to the winner of the draw", firstRound)
}

func writeSportGenesis(t *testing.T, dir string, nodes []*node) string {
	alloc := map[string]interface{}{}
	extra := &types.SportExtra{Seal: []byte{}, CommittedSeal: [][]byte{}}
	for _, n := range nodes {
		extra.Fullnodes = append(extra.Fullnodes, n.address)
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	payload, err := rlp.EncodeToBytes(&extra)
	require.NoError(t, err)

	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": true,
			"sport": map[string]interface{}{"epoch": 30000, "policy": uint64(sport.Lottery)},
		},
		"extraData":  fmt.Sprintf("0x%064x%x", 0, payload),
		"mixHash":    types.SportDigest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}
