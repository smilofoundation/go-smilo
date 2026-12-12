package params

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The raft section reads from the genesis, and a config without it dumps without it (the genesis hash of every other chain stays).
func TestRaftConfigJSON(t *testing.T) {
	var c ChainConfig
	in := `{"chainId":1,"raft":{"members":["0x0100000000000000000000000000000000000000","0x0200000000000000000000000000000000000000","0x0300000000000000000000000000000000000000"],"block-period":2,"tick-ms":50,"election-ticks":20}}`
	if err := json.Unmarshal([]byte(in), &c); err != nil {
		t.Fatal(err)
	}
	if c.Raft == nil || len(c.Raft.Members) != 3 || c.Raft.Members[1] != (common.Address{2}) || c.Raft.BlockPeriod != 2 || c.Raft.TickMs != 50 || c.Raft.ElectionTicks != 20 {
		t.Fatalf("read %+v", c.Raft)
	}
	if err := c.Raft.Check(); err != nil {
		t.Fatal(err)
	}
	if c.String() == "" || c.Raft.String() != "raft" {
		t.Fatalf("string %q", c.String())
	}
	out, _ := json.Marshal(&ChainConfig{})
	if string(out) != "" && json.Valid(out) && contains(string(out), `"raft"`) {
		t.Fatalf("a config without the section dumps it: %s", out)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
