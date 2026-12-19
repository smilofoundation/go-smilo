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

// The voting of HotStuff takes the BLS key of a new validator, QBFT has no certificates of this kind.
func TestVotingModules(t *testing.T) {
	for _, engine := range []string{"hotstuff", "qbft"} {
		js := Modules[engine]
		if !strings.Contains(js, "property: '"+engine+"'") || !strings.Contains(js, "call: '"+engine+"_propose', params: 2") || strings.Contains(js, "MORE") {
			t.Errorf("module %q: %s", engine, js)
		}
		with := strings.Contains(js, "call: 'hotstuff_propose', params: 4") && strings.Contains(js, "call: 'hotstuff_blsKey'")
		if with != (engine == "hotstuff") {
			t.Errorf("module %q, keys: %v", engine, with)
		}
	}
}

func TestEvidenceInTheConsole(t *testing.T) {
	if !strings.Contains(Modules["hotstuff"], "call: 'hotstuff_getEvidence'") || strings.Contains(Modules["qbft"], "getEvidence") {
		t.Fatal("getEvidence is a method of the hotstuff module")
	}
}
