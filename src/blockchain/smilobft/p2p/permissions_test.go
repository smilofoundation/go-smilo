package p2p

import (
	"encoding/json"
	"io/ioutil"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// With --permissioned a node talks to the nodes of permissioned-nodes.json,
// except those of disallowed-nodes.json.
func TestIsNodePermissioned(t *testing.T) {
	dir, err := ioutil.TempDir("", "permissions")
	require.NoError(t, err)
	defer os.RemoveAll(dir)

	nodes := make([]*enode.Node, 3)
	for i := range nodes {
		nodes[i] = enode.NewV4(&newkey().PublicKey, net.IP{127, 0, 0, 1}, 30303, 30303)
	}
	listed, banned, unknown := nodes[0], nodes[1], nodes[2]
	write := func(file string, nodes ...*enode.Node) {
		urls := make([]string, len(nodes))
		for i, node := range nodes {
			urls[i] = node.URLv4()
		}
		blob, err := json.Marshal(urls)
		require.NoError(t, err)
		require.NoError(t, ioutil.WriteFile(filepath.Join(dir, file), blob, 0600))
	}
	permitted := func(node *enode.Node) bool {
		return isNodePermissioned(node.ID().String(), listed.ID().String(), dir, "OUTGOING")
	}

	assert.False(t, permitted(listed), "no list at all")

	write(params.PERMISSIONED_CONFIG, listed, banned)
	assert.True(t, permitted(listed))
	assert.True(t, permitted(banned), "nothing is disallowed yet")
	assert.False(t, permitted(unknown))

	// the disallowed list holds the node's ID or a URL which contains it
	blob, err := json.Marshal([]string{banned.ID().String()})
	require.NoError(t, err)
	require.NoError(t, ioutil.WriteFile(filepath.Join(dir, params.BLACKLIST_CONFIG), blob, 0600))
	assert.True(t, permitted(listed))
	assert.False(t, permitted(banned))
}
