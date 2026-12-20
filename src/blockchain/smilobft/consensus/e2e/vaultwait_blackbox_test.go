//go:build linux
// +build linux

package e2e

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
)

// A party whose private transaction manager is down does not take a block with a private transaction: it would run
// without the payload and have another private state than the other parties, for good. It waits, answers meanwhile,
// can be stopped, and goes on when its manager is back (#293).
func TestAPartyWaitsForItsVault(t *testing.T) {
	for _, engine := range []string{"tendermint", "jolteon"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			var nw *network
			if engine == "jolteon" {
				nw = startJolteon(t)
			} else {
				nw = newNetwork(t)
				nw.startValidators(writeGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,tendermint,admin")
			}
			nodes := nw.nodes
			waitForBlock(t, nodes, 3)

			// the party is away while the transaction is sent to it: the manager of the sender has to reach its manager
			party, others := nodes[3], nodes[:3]
			party.interruptGeth()
			var hash common.Hash
			eventually(t, 60*time.Second, "transaction submission", func() error {
				return nodes[0].client.Call(&hash, "eth_sendTransaction", map[string]interface{}{
					"from": nodes[0].address, "data": storeContract, "gas": "0x30d40", "gasPrice": "0x0",
					"privateFor": []string{party.publicKey},
				})
			})
			block := waitReceipts(t, others, hash)
			var receipt txReceipt
			require.NoError(t, nodes[0].client.Call(&receipt, "eth_getTransactionReceipt", hash))
			require.NotNil(t, receipt.ContractAddress)

			nw.stopVault(3)
			startParty := func() {
				nw.restartGeth(3, nw.genesisFile)
				if engine == "jolteon" {
					for _, other := range others {
						connectPeer(t, party, other)
					}
				}
			}
			startParty()
			log := func() string {
				content, err := os.ReadFile(filepath.Join(party.dir, "geth-restart.log"))
				require.NoError(t, err)
				return string(content)
			}
			eventually(t, 120*time.Second, "the party waits for its manager", func() error {
				if !strings.Contains(log(), "the vault cannot be reached") {
					return errors.New("not waiting yet")
				}
				return nil
			})
			// it goes on answering, stays before the block, and the others go on
			before, err := blockNumber(nodes[0].client)
			require.NoError(t, err)
			for i := 0; i < 15; i++ {
				head, err := blockNumber(party.client)
				require.NoError(t, err)
				require.Less(t, head, block, "the party took the block without the payload")
				time.Sleep(time.Second)
			}
			after, err := blockNumber(nodes[0].client)
			require.NoError(t, err)
			require.Greater(t, after, before, "the other validators go on")
			require.NotContains(t, log(), "BAD BLOCK")

			// it ends when it is asked to, while it waits
			asked := time.Now()
			party.interruptGeth()
			require.True(t, time.Since(asked) < 30*time.Second, "the node did not stop while it waited: %s", time.Since(asked))

			startParty()
			nw.startVault(3)
			eventually(t, 120*time.Second, "the party catches up", func() error {
				head, err := blockNumber(party.client)
				if err != nil {
					return err
				}
				if head < before {
					return fmt.Errorf("at block %d of %d", head, before)
				}
				return nil
			})
			for i, n := range []*node{nodes[0], party} {
				var stored hexutil.Bytes
				require.NoError(t, n.client.Call(&stored, "eth_getStorageAt", receipt.ContractAddress, "0x0", "latest"))
				require.Equal(t, common.BigToHash(big.NewInt(42)), common.BytesToHash(stored), "party %d", i)
			}
			checkSameBlocks(t, nodes)
		})
	}
}
