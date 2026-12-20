//go:build linux
// +build linux

package e2e

import (
	"context"
	"encoding/json"
	"io/ioutil"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/params"
)

// A chain whose genesis has a gas limit below the minimum of a chain with SmiloPay goes on, and the limit climbs by
// less than 1/1024 a block: the miner builds what the header rules take (#288). The same with London, from the first
// block and from a later one, where the gas limit of the parent counts twice.
func TestChainsWhichStartBelowTheMinimumGasLimit(t *testing.T) {
	const low = 150_000_000
	require.Less(t, uint64(low), params.MinGasLimit)

	for _, test := range []struct {
		name    string
		genesis func(*testing.T, string, []*node) string
		rpc     string
		london  int // -1: none
	}{
		{"raft", writeRaftGenesis, "eth,net,web3,personal,raft,admin", -1},
		{"qbft with London at block 3", writeQBFTGenesis, "eth,net,web3,personal,qbft,admin", 3},
		{"tendermint with London", writeGenesis, "eth,net,web3,personal,admin", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			nw := newNetwork(t)
			path := test.genesis(t, nw.dir, nw.nodes)
			raw, err := ioutil.ReadFile(path)
			require.NoError(t, err)
			var genesis map[string]interface{}
			require.NoError(t, json.Unmarshal(raw, &genesis))
			genesis["gasLimit"] = "0x8f0d180" // low
			if test.london >= 0 {
				// London needs the forks before it
				for _, fork := range []string{"istanbulBlock", "berlinBlock", "londonBlock"} {
					genesis["config"].(map[string]interface{})[fork] = test.london
				}
			}
			writeJSON(t, path, genesis)

			nw.startValidators(path, test.rpc)
			if !genesisIsTendermint(t, path) {
				for i, n := range nw.nodes {
					for _, other := range nw.nodes[i+1:] {
						connectPeer(t, n, other)
					}
				}
			}
			const blocks = 10
			waitForBlock(t, nw.nodes, blocks)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			client := ethclient.NewClient(nw.nodes[0].client)
			parent, err := client.HeaderByNumber(ctx, big.NewInt(0))
			require.NoError(t, err)
			require.Equal(t, uint64(low), parent.GasLimit, "the genesis")
			for number := int64(1); number <= blocks; number++ {
				header, err := client.HeaderByNumber(ctx, big.NewInt(number))
				require.NoError(t, err)
				limit := parent.GasLimit
				if int(number) == test.london && number > 0 {
					limit *= params.ElasticityMultiplier
				}
				step := limit / params.GasLimitBoundDivisor
				if int(number) == test.london {
					// twice the limit is above the ceiling of the miner, which takes one step down
					require.Less(t, header.GasLimit, limit, "block %d", number)
				} else if test.london < 0 || int(number) < test.london || test.london == 0 {
					require.Greater(t, header.GasLimit, parent.GasLimit, "block %d climbs", number)
				}
				require.InDelta(t, float64(limit), float64(header.GasLimit), float64(step), "block %d", number)
				require.Equal(t, test.london >= 0 && int(number) >= test.london, header.BaseFee != nil, "base fee of block %d", number)
				parent = header
			}
			t.Logf("gas limit of block %d: %d", blocks, parent.GasLimit)
		})
	}
}
