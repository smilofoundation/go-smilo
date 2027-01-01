package web3ext

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"go-smilo/src/blockchain/smilobft/consensus/chainedhotstuff"
	"go-smilo/src/blockchain/smilobft/consensus/fasthotstuff"
	"go-smilo/src/blockchain/smilobft/consensus/jolteon"
	"go-smilo/src/blockchain/smilobft/consensus/monadbft"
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
	if !strings.Contains(Modules["hotstuff"], "call: 'hotstuff_getEvidence'") || strings.Contains(Modules["hotstuff"], "qbft_") {
		t.Fatal("getEvidence is a method of the hotstuff module")
	}
	for _, call := range []string{"qbft_getEvidence", "qbft_getEvidenceById", "qbft_checkEvidence"} {
		if !strings.Contains(Modules["qbft"], "call: '"+call+"'") {
			t.Fatalf("the qbft module has no %s", call)
		}
	}
	for _, other := range []string{"istanbul", "sport", "sportdao"} {
		if strings.Contains(Modules[other], "Evidence") {
			t.Fatalf("%s has evidence in the console", other)
		}
	}
}

// The console objects of the chained engines (jolteon, chainedhotstuff, fasthotstuff, monadbft) compile, hold no placeholder, and every
// call they name is a method which the RPC API of the engine has (a call to a method which is not there fails only when it is made).
func TestChainedEngineModules(t *testing.T) {
	apis := map[string]reflect.Type{
		"jolteon":         reflect.TypeOf(&jolteon.API{}),
		"chainedhotstuff": reflect.TypeOf(&chainedhotstuff.API{}),
		"fasthotstuff":    reflect.TypeOf(&fasthotstuff.API{}),
		"monadbft":        reflect.TypeOf(&monadbft.API{}),
	}
	call := regexp.MustCompile(`(?:call|getter): '([a-zA-Z]+)_([a-zA-Z]+)'`)
	for engine, api := range apis {
		js, ok := Modules[engine]
		if !ok {
			t.Errorf("the console has no module %q", engine)
			continue
		}
		if _, err := goja.Compile(engine+".js", js, false); err != nil {
			t.Errorf("module %q does not compile: %v", engine, err)
		}
		for _, placeholder := range []string{"ENGINE", "MORE", "PROPS"} {
			if strings.Contains(js, placeholder) {
				t.Errorf("module %q holds %s", engine, placeholder)
			}
		}
		if !strings.Contains(js, "property: '"+engine+"'") {
			t.Errorf("module %q does not define its property", engine)
		}
		names := call.FindAllStringSubmatch(js, -1)
		if len(names) == 0 {
			t.Errorf("module %q has no call", engine)
		}
		for _, m := range names {
			if m[1] != engine {
				t.Errorf("module %q calls %s_%s", engine, m[1], m[2])
				continue
			}
			method := strings.ToUpper(m[2][:1]) + m[2][1:]
			if _, ok := api.MethodByName(method); !ok {
				t.Errorf("module %q calls %s_%s: the API has no method %s", engine, m[1], m[2], method)
			}
		}
		for _, m := range []string{"status", "validators", "blsKey"} {
			if !strings.Contains(js, "call: '"+engine+"_"+m+"'") {
				t.Errorf("module %q has no %s", engine, m)
			}
		}
		// the votes and the evidence are the ones of the engines which have them
		for _, m := range []string{"propose", "discard", "getVotes", "getValidators", "proposals"} {
			if !strings.Contains(js, engine+"_"+m+"'") {
				t.Errorf("module %q has no %s", engine, m)
			}
		}
		// every engine of this family keeps evidence
		if !strings.Contains(js, engine+"_getEvidence'") {
			t.Errorf("module %q, getEvidence: none", engine)
		}
	}
}
