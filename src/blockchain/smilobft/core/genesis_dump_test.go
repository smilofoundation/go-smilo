package core

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "geth dumpgenesis" writes a genesis out as JSON, for "geth init" to read back.
func TestDumpedGenesisKeepsItsHash(t *testing.T) {
	for name, genesis := range map[string]*Genesis{
		"default": DefaultGenesisBlock(),
		"testnet": DefaultTestnetGenesisBlock(),
		"rinkeby": DefaultRinkebyGenesisBlock(),
		"goerli":  DefaultGoerliGenesisBlock(),
		"sport":   DefaultSportGenesisBlock(),
	} {
		blob, err := json.Marshal(genesis)
		require.NoError(t, err, name)
		var read Genesis
		require.NoError(t, json.Unmarshal(blob, &read), name)
		assert.Equal(t, genesis.ToBlock(nil).Hash(), read.ToBlock(nil).Hash(), name)
	}
}
