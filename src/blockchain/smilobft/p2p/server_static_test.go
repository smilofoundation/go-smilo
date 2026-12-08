package p2p

import (
	"encoding/json"
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/internal/testlog"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

func startTestNode(t *testing.T, config Config) *Server {
	config.PrivateKey = newkey()
	config.ListenAddr = "127.0.0.1:0"
	config.Logger = testlog.Logger(t, log.LevelError)
	srv := &Server{Config: config}
	require.NoError(t, srv.Start())
	return srv
}

// A permissioned node has no discovery and no dynamic dial slots. It dials its
// whitelist, which arrives from the chain once the node runs.
func TestPermissionedServerDialsWhitelist(t *testing.T) {
	other := startTestNode(t, Config{MaxPeers: 10, NoDiscovery: true})
	defer other.Stop()

	dir, err := ioutil.TempDir("", "permissioned")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	list, err := json.Marshal([]string{other.Self().URLv4()})
	require.NoError(t, err)
	require.NoError(t, ioutil.WriteFile(filepath.Join(dir, params.PERMISSIONED_CONFIG), list, 0600))

	node := startTestNode(t, Config{MaxPeers: 10, EnableNodePermissionFlag: true, DataDir: dir})
	defer node.Stop()
	node.UpdateWhitelist([]*enode.Node{other.Self()})

	assert.Eventually(t, func() bool { return node.PeerCount() == 1 && other.PeerCount() == 1 },
		5*time.Second, 10*time.Millisecond)
}

// Static peers are dialed, and kept, however many peers there are: the
// validators of a BFT chain are often listed that way.
func TestServerDialsEveryStaticPeer(t *testing.T) {
	var static []*enode.Node
	for i := 0; i < 4; i++ {
		other := startTestNode(t, Config{MaxPeers: 10, NoDiscovery: true})
		defer other.Stop()
		static = append(static, other.Self())
	}
	node := startTestNode(t, Config{MaxPeers: 1, NoDiscovery: true, StaticNodes: static})
	defer node.Stop()

	assert.Eventually(t, func() bool { return node.PeerCount() == len(static) },
		5*time.Second, 10*time.Millisecond, "peers: %d", node.PeerCount())
}
