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

// A node which is not a validator of Jolteon, chained HotStuff, MonadBFT or Fast-HotStuff follows the chain by the normal sync, and its
// head is a block which the header of a child certifies, so it is behind the head of the validators by a block or more but never
// ahead of it, and every block it has is the block of the validators (#302).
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
			fclient, vclient := ethclient.NewClient(follower.client), ethclient.NewClient(nw.nodes[0].client)
			for i := 0; i < 5; i++ {
				// the follower first: the validators only go forward
				fhead, err := fclient.HeaderByNumber(ctx, nil)
				require.NoError(t, err)
				vhead, err := vclient.HeaderByNumber(ctx, nil)
				require.NoError(t, err)
				require.LessOrEqual(t, fhead.Number.Uint64(), vhead.Number.Uint64(), "the follower is not ahead of the validators")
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
