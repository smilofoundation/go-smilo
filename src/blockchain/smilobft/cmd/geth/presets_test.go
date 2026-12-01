package main

import (
	"os"
	"testing"
)

// The network flags start a node on a new data directory, and again on the same
// one.
func TestNetworkPresetsStart(t *testing.T) {
	for _, preset := range []struct{ flag, networkID, genesis string }{
		{"--sport", "20080914", "0xe6ff29360c8524bfc8a07a07f1804bc6a81643a3d00e9320686de4055f713c3b"},
		{"--testnet", "10", "0x853e0fbdc73a57c3f74b5716ce778fe0dd45025d00c3f016b9cc33bac7b0d92e"},
	} {
		preset := preset
		t.Run(preset.flag, func(t *testing.T) {
			datadir := tmpdir(t)
			defer os.RemoveAll(datadir)

			for start := 0; start < 2; start++ {
				geth := runGeth(t, preset.flag,
					"--datadir", datadir, "--maxpeers", "0", "--port", "0",
					"--nodiscover", "--nat", "none", "--ipcdisable",
					"--exec", "net.version + ' ' + eth.getBlock(0).hash", "console")
				geth.ExpectRegexp(preset.networkID + " " + preset.genesis)
				geth.ExpectExit()
				if status := geth.ExitStatus(); status != 0 {
					t.Fatalf("start %d: exit status %d:\n%s", start, status, geth.StderrText())
				}
			}
		})
	}
}
