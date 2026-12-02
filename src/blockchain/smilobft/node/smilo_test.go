package node

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/plugin"
	"go-smilo/src/blockchain/smilobft/rpc"
)

type countingLifecycle struct{ started, stopped int }

func (l *countingLifecycle) Start() error { l.started++; return nil }
func (l *countingLifecycle) Stop() error  { l.stopped++; return nil }

// The registered lifecycles are found by their type, as the code which needs the one it
// registered does it (the permission control of Quorum).
func TestLifecycleByType(t *testing.T) {
	stack, err := New(&Config{})
	require.NoError(t, err)
	defer stack.Close()

	var missing *countingLifecycle
	assert.Equal(t, ErrServiceUnknown, stack.Lifecycle(&missing))
	assert.Nil(t, missing)

	registered := &countingLifecycle{}
	stack.RegisterLifecycle(registered)
	var found *countingLifecycle
	require.NoError(t, stack.Lifecycle(&found))
	assert.True(t, registered == found)

	require.NoError(t, stack.Start())
	assert.Equal(t, 1, registered.started)
}

// A node has a plugin manager, an empty one until plugins are set up, and the node
// info tells about its plugins.
func TestPluginManagerOfNode(t *testing.T) {
	stack, err := New(&Config{})
	require.NoError(t, err)
	defer stack.Close()

	require.NotNil(t, stack.PluginManager())
	assert.False(t, stack.PluginManager().IsEnabled(plugin.PluginInterfaceName("security")))

	replacement := plugin.NewEmptyPluginManager()
	stack.SetPluginManager(replacement)
	assert.True(t, stack.PluginManager() == replacement)

	require.NoError(t, stack.Start())
	client, err := stack.Attach()
	require.NoError(t, err)
	defer client.Close()
	var info map[string]interface{}
	require.NoError(t, client.Call(&info, "admin_nodeInfo"))
	_, hasPlugins := info["plugins"]
	assert.True(t, hasPlugins, "admin.nodeInfo has no plugins: %v", info)
}

// The services which wait for the in-process RPC server, such as the permission control,
// are told when it is ready.
func TestInProcServerReadyEvent(t *testing.T) {
	stack, err := New(&Config{})
	require.NoError(t, err)
	defer stack.Close()

	// The event is posted to the subscribers while the node starts, and the post waits for
	// them: the permission control reads it in a goroutine of its own, and so does this.
	sub := stack.EventMux().Subscribe(rpc.InProcServerReadyEvent{})
	defer sub.Unsubscribe()
	ready := make(chan struct{})
	go func() {
		<-sub.Chan()
		close(ready)
	}()
	require.NoError(t, stack.Start())

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the in-process server was never reported as ready")
	}
}
