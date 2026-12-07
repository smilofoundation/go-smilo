package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// go-ethereum 1.10.5 removes --vm.evm, --vm.ewasm and the config fields EVMInterpreter and
// EWASMInterpreter, which nothing reads. A command line or a config file of an operator which has
// them must still start the node.
func TestConfigWithRemovedInterpreterFields(t *testing.T) {
	file := writeConfig(t, "[Eth]\nNetworkId = 5\nEVMInterpreter = \"x\"\nEWASMInterpreter = \"y\"\n")
	defer os.Remove(file)

	var cfg gethConfig
	require.NoError(t, loadConfig(file, &cfg))
	assert.Equal(t, uint64(5), cfg.Eth.NetworkId)
}

func TestInterpreterFlagsStayAsDeprecated(t *testing.T) {
	have := map[string]bool{}
	for _, flag := range app.Flags {
		have[flag.Names()[0]] = true
	}
	assert.True(t, have["vm.evm"], "--vm.evm is not a flag of the app")
	assert.True(t, have["vm.ewasm"], "--vm.ewasm is not a flag of the app")
}
