package web3ext

import (
	"strings"
	"testing"
)

// go-ethereum 1.10.5 removes the shh module of the console with whisper. go-smilo ships its own
// whisper, and `typeof shh` has to stay `object`.
func TestConsoleModulesOfGoSmilo(t *testing.T) {
	for _, name := range []string{"admin", "debug", "eth", "miner", "net", "personal", "rpc", "shh", "txpool"} {
		js, ok := Modules[name]
		if !ok {
			t.Errorf("the console has no module %q", name)
			continue
		}
		if !strings.Contains(js, "property: '"+name+"'") {
			t.Errorf("module %q does not define its property", name)
		}
	}
}
