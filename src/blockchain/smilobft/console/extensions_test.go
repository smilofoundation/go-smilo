package console

import (
	"io/ioutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/internal/jsre"
	"go-smilo/src/blockchain/smilobft/internal/web3ext"
)

// The console runs the extension of every module a node offers, and fails to
// start if one of them fails. Load all of them, the test node offers only some.
func TestEveryExtensionLoads(t *testing.T) {
	re := jsre.New("", ioutil.Discard)
	defer re.Stop(false)
	c := &Console{jsre: re, printer: ioutil.Discard}
	c.initConsoleObject()
	require.NoError(t, c.initWeb3(newBridge(nil, nil, ioutil.Discard)))

	for name, code := range web3ext.Modules {
		assert.NoError(t, re.Compile(name+".js", code), name)
	}
}
