//go:build linux
// +build linux

package e2e

import (
	"context"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/ethclient"
)

// A node which is not a validator of Jolteon, chained HotStuff, MonadBFT or Fast-HotStuff follows the chain by the normal sync: it is
// never ahead of the validators, every block it has is the block of the validators, and it goes on with the chain. This shows that the
// sync and the fetcher still bring the node to the chain when its head is the parent of the newest block (#302). It passes on the old code
// too: what the head is (a block which a child certifies) is shown by the unit tests TestFollower* and TestCertifiedByChild*.
func TestChainedEnginesFollower(t *testing.T) {
	for _, engine := range []struct {
		name  string
		start func(t *testing.T) *network
	}{
		{"jolteon", startJolteon},
		{"chainedhotstuff", startChainedHotStuff},
		{"monadbft", startMonad},
		{"fasthotstuff", startFastHotStuff},
	} {
		engine := engine
		t.Run(engine.name, func(t *testing.T) {
			nw := engine.start(t)
			follower := startRelay(t, nw, nw.genesisFile, "follower")
			for _, v := range nw.nodes {
				var added bool
				require.NoError(t, follower.client.Call(&added, "admin_addPeer", enodeOf(v)))
			}
			// the follower follows: it takes the blocks in jumps (the sync does not start for a peer which is ahead by a few blocks)
			waitForBlock(t, nw.nodes, 30)
			waitForBlockWithin(t, []*node{follower}, 20, 3*time.Minute)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fclient := ethclient.NewClient(follower.client)
			for i := 0; i < 5; i++ {
				// the follower first: the validators only go forward
				fhead, err := fclient.HeaderByNumber(ctx, nil)
				require.NoError(t, err)
				// the validators are not on one block: the follower is fed by any of them, so it is compared with the highest
				var vhead uint64
				vclient := ethclient.NewClient(nw.nodes[0].client)
				for _, v := range nw.nodes {
					number, err := blockNumber(v.client)
					require.NoError(t, err)
					if number >= vhead {
						vhead, vclient = number, ethclient.NewClient(v.client)
					}
				}
				require.LessOrEqual(t, fhead.Number.Uint64(), vhead, "the follower is not ahead of the validators")
				for _, number := range []*big.Int{big.NewInt(1), new(big.Int).Div(fhead.Number, big.NewInt(2)), fhead.Number} {
					f, err := fclient.HeaderByNumber(ctx, number)
					require.NoError(t, err)
					v, err := vclient.HeaderByNumber(ctx, number)
					require.NoError(t, err)
					require.Equal(t, v.Hash(), f.Hash(), "block %d of the follower is the one of the validators", number)
				}
				time.Sleep(2 * time.Second)
			}
			// it is not stuck: it goes on with the chain
			before, err := blockNumber(follower.client)
			require.NoError(t, err)
			waitForBlockWithin(t, []*node{follower}, before+4, 3*time.Minute)

			log, err := os.ReadFile(filepath.Join(follower.dir, "geth.log"))
			require.NoError(t, err)
			require.False(t, strings.Contains(string(log), "BAD BLOCK"), "the follower took a bad block")
		})
	}
}
