// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The proof of work is gone: its commands are not commands any more, and its flags and config keys are still accepted (and
// do nothing), so that the command line or the config file of an operator which has them starts the node.
func TestProofOfWorkCommandsAreGone(t *testing.T) {
	have := map[string]bool{}
	for _, c := range app.Commands {
		have[c.Name] = true
	}
	assert.False(t, have["makecache"], "geth makecache is still a command")
	assert.False(t, have["makedag"], "geth makedag is still a command")
	assert.True(t, have["version"] && have["qbftextradata"], "the commands next to them went too")
}

func TestEthashFlagsStayAndDoNothing(t *testing.T) {
	flags := map[string]string{}
	for _, f := range app.Flags {
		if u, ok := f.(interface{ GetUsage() string }); ok {
			flags[f.Names()[0]] = u.GetUsage()
		}
	}
	for _, name := range []string{"ethash.cachedir", "ethash.cachesinmem", "ethash.cachesondisk", "ethash.cacheslockmmap",
		"ethash.dagdir", "ethash.dagsinmem", "ethash.dagsondisk", "ethash.dagslockmmap", "fakepow"} {
		usage, ok := flags[name]
		require.True(t, ok, "--%s is not a flag of the app", name)
		assert.True(t, strings.Contains(usage, "no effect"), "--%s says %q", name, usage)
	}
}

func TestConfigWithEthashKeysStillLoads(t *testing.T) {
	file := writeConfig(t, "[Eth]\nNetworkId = 5\nPowMode = 4\n[Eth.Ethash]\nCacheDir = \"ethash\"\nCachesInMem = 2\nDatasetsOnDisk = 2\nPowMode = 0\n")
	defer os.Remove(file)
	var cfg gethConfig
	require.NoError(t, loadConfig(file, &cfg))
	assert.Equal(t, uint64(5), cfg.Eth.NetworkId)
	assert.Equal(t, 2, cfg.Eth.Ethash.CachesInMem)
}
