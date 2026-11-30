package rpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rate limited in process client is go-smilo's own: the node uses it when
// the RPC rates are set. A go-ethereum merge can break it unnoticed.
func TestInProcClientWithRate(t *testing.T) {
	server := newTestServer()
	defer server.Stop()

	client := DialInProcWithRate(server, 1<<20, 1<<20)
	defer client.Close()

	for i := 0; i < 3; i++ {
		var result echoResult
		require.NoError(t, client.Call(&result, "test_echo", "hello", i, &echoArgs{"world"}))
		assert.Equal(t, echoResult{"hello", i, &echoArgs{"world"}}, result)
	}
}
