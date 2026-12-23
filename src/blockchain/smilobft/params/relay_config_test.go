package params

import (
	"encoding/json"
	"strings"
	"testing"
)

// The key "relay" of the four chained engines reads from the genesis, is false when it is not there, and is not written when it is
// false: the genesis of a chain which does not use it has the bytes it had.
func TestRelayKeyOfTheChainedEngines(t *testing.T) {
	vals := `["0x0100000000000000000000000000000000000000","0x0200000000000000000000000000000000000000","0x0300000000000000000000000000000000000000","0x0400000000000000000000000000000000000000"]`
	for _, name := range []string{"jolteon", "chainedhotstuff", "fasthotstuff", "monadbft"} {
		relay := func(c *ChainConfig) bool {
			switch name {
			case "jolteon":
				return c.Jolteon.Relay
			case "chainedhotstuff":
				return c.ChainedHotStuff.Relay
			case "fasthotstuff":
				return c.FastHotStuff.Relay
			}
			return c.MonadBFT.Relay
		}
		var on, off ChainConfig
		if err := json.Unmarshal([]byte(`{"chainId":1,"`+name+`":{"validators":`+vals+`,"relay":true}}`), &on); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := json.Unmarshal([]byte(`{"chainId":1,"`+name+`":{"validators":`+vals+`}}`), &off); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !relay(&on) || relay(&off) {
			t.Errorf("%s: relay on %v, off %v", name, relay(&on), relay(&off))
		}
		onJSON, _ := json.Marshal(&on)
		offJSON, _ := json.Marshal(&off)
		if !strings.Contains(string(onJSON), `"relay":true`) {
			t.Errorf("%s: the key is lost: %s", name, onJSON)
		}
		if strings.Contains(string(offJSON), "relay") {
			t.Errorf("%s: a config without the key writes it: %s", name, offJSON)
		}
	}
}
