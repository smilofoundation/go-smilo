package main

import (
	"bufio"
	"io/ioutil"
	"regexp"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/metrics"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	whisper "go-smilo/src/blockchain/smilobft/whisper/whisperv6"
)

const configKeysFile = "testdata/config-keys.txt"

// configKeys lists the keys which `geth dumpconfig` writes for the default configuration, as
// "[Section] Key" lines.
func configKeys(t *testing.T) string {
	cfg := gethConfig{
		Eth:     ethconfig.Defaults,
		Shh:     whisper.DefaultConfig,
		Node:    defaultNodeConfig(),
		Metrics: metrics.DefaultConfig,
	}
	cfg.Eth.Genesis = nil
	out, err := tomlSettings.Marshal(&cfg)
	require.NoError(t, err)

	section := regexp.MustCompile(`^\[(.+)\]$`)
	key := regexp.MustCompile(`^([A-Za-z0-9_]+) =`)
	var keys strings.Builder
	current := ""
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if m := section.FindStringSubmatch(line); m != nil {
			current = m[1]
		} else if m := key.FindStringSubmatch(line); m != nil {
			keys.WriteString("[" + current + "] " + m[1] + "\n")
		}
	}
	return keys.String()
}

// A release which writes a key in its config file which the release before it does not know is
// refused by the old one ("field 'X' is not defined"). A merge of go-ethereum brings new keys in
// without notice (1.10.2 added Ethash.NotifyFull, for a remote sealer go-smilo does not have).
// testdata/config-keys.txt is what `geth dumpconfig` of the last release writes: add a key to it
// on purpose, and say so in the release notes.
func TestConfigKeysAreTheOnesOfTheLastRelease(t *testing.T) {
	data, err := ioutil.ReadFile(configKeysFile)
	require.NoError(t, err)
	known := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		known[line] = true
	}
	for _, line := range strings.Split(strings.TrimSpace(configKeys(t)), "\n") {
		require.True(t, known[line], "%s is a new key of the config file: the release before refuses it", line)
	}
}
