// Copyright 2014 The go-ethereum Authors
// This file is part of go-ethereum.
//
// go-ethereum is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// go-ethereum is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with go-ethereum. If not, see <http://www.gnu.org/licenses/>.

// Package utils contains internal helper functions for go-ethereum commands.
package utils

import (
	"flag"
	"go-smilo/src/blockchain/smilobft/node"
	"io/ioutil"
	"os"
	"path"
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/urfave/cli/v2"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
)

func TestSetPlugins_whenPluginsNotEnabled(t *testing.T) {
	arbitraryNodeConfig := &node.Config{}
	arbitraryCLIContext := cli.NewContext(nil, &flag.FlagSet{}, nil)

	assert.NoError(t, setPlugins(arbitraryCLIContext, arbitraryNodeConfig))

	assert.Nil(t, arbitraryNodeConfig.Plugins)
}

func TestSetPlugins_whenInvalidFlagsCombination(t *testing.T) {
	arbitraryNodeConfig := &node.Config{}
	fs := &flag.FlagSet{}
	fs.String(PluginSettingsFlag.Name, "", "")
	fs.Bool(PluginSkipVerifyFlag.Name, true, "")
	fs.Bool(PluginLocalVerifyFlag.Name, true, "")
	fs.String(PluginPublicKeyFlag.Name, "", "")
	arbitraryCLIContext := cli.NewContext(nil, fs, nil)
	assert.NoError(t, arbitraryCLIContext.Set(PluginSettingsFlag.Name, "arbitrary value"))

	verifyErrorMessage(t, arbitraryCLIContext, arbitraryNodeConfig, "only --plugins.skipverify or --plugins.localverify must be set")

	assert.NoError(t, arbitraryCLIContext.Set(PluginSkipVerifyFlag.Name, "false"))
	assert.NoError(t, arbitraryCLIContext.Set(PluginLocalVerifyFlag.Name, "false"))
	assert.NoError(t, arbitraryCLIContext.Set(PluginPublicKeyFlag.Name, "arbitry value"))

	verifyErrorMessage(t, arbitraryCLIContext, arbitraryNodeConfig, "--plugins.localverify is required for setting --plugins.publickey")
}

func TestSetPlugins_whenInvalidPluginSettingsURL(t *testing.T) {
	arbitraryNodeConfig := &node.Config{}
	fs := &flag.FlagSet{}
	fs.String(PluginSettingsFlag.Name, "", "")
	arbitraryCLIContext := cli.NewContext(nil, fs, nil)
	assert.NoError(t, arbitraryCLIContext.Set(PluginSettingsFlag.Name, "arbitrary value"))

	verifyErrorMessage(t, arbitraryCLIContext, arbitraryNodeConfig, "plugins: unable to create reader due to unsupported scheme ")
}

func TestSetImmutabilityThreshold(t *testing.T) {
	fs := &flag.FlagSet{}
	fs.Int(QuorumImmutabilityThreshold.Name, 0, "")
	arbitraryCLIContext := cli.NewContext(nil, fs, nil)
	assert.NoError(t, arbitraryCLIContext.Set(QuorumImmutabilityThreshold.Name, strconv.Itoa(100000)))
	assert.True(t, arbitraryCLIContext.IsSet(QuorumImmutabilityThreshold.Name) == true, "immutability threshold flag not set")
	assert.True(t, arbitraryCLIContext.Int(QuorumImmutabilityThreshold.Name) == 100000, "immutability threshold value not set")
}

func TestSetPlugins_whenTypical(t *testing.T) {
	tmpDir, err := ioutil.TempDir("", "q-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()
	arbitraryJSONFile := path.Join(tmpDir, "arbitary.json")
	if err := ioutil.WriteFile(arbitraryJSONFile, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	arbitraryNodeConfig := &node.Config{}
	fs := &flag.FlagSet{}
	fs.String(PluginSettingsFlag.Name, "", "")
	arbitraryCLIContext := cli.NewContext(nil, fs, nil)
	assert.NoError(t, arbitraryCLIContext.Set(PluginSettingsFlag.Name, "file://"+arbitraryJSONFile))

	assert.NoError(t, setPlugins(arbitraryCLIContext, arbitraryNodeConfig))

	assert.NotNil(t, arbitraryNodeConfig.Plugins)
}

func verifyErrorMessage(t *testing.T, ctx *cli.Context, cfg *node.Config, expectedMsg string) {
	err := setPlugins(ctx, cfg)
	assert.EqualError(t, err, expectedMsg)
}

func Test_SplitTagsFlag(t *testing.T) {
	tests := []struct {
		name string
		args string
		want map[string]string
	}{
		{
			"2 tags case",
			"host=localhost,bzzkey=123",
			map[string]string{
				"host":   "localhost",
				"bzzkey": "123",
			},
		},
		{
			"1 tag case",
			"host=localhost123",
			map[string]string{
				"host": "localhost123",
			},
		},
		{
			"empty case",
			"",
			map[string]string{},
		},
		{
			"garbage",
			"smth=smthelse=123",
			map[string]string{
				"smth": "smthelse=123",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SplitTagsFlag(tt.args); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("splitTagsFlag() = %v, want %v", got, tt.want)
			}
		})
	}
}

// --nogossip (Autonity 0.14.0) turns off the gossip of the consensus messages: it reaches the node configuration, and
// stays off when the flag is not given.
func TestSetNodeConfigNoGossip(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"flag not given", nil, false},
		{"flag given", []string{"--" + NoGossip.Name}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := cli.NewApp()
			app.Flags = []cli.Flag{NoGossip, DataDirFlag}
			var cfg node.Config
			app.Action = func(ctx *cli.Context) error {
				SetNodeConfig(ctx, &cfg)
				return nil
			}
			dir, err := ioutil.TempDir("", "nogossip-")
			assert.NoError(t, err)
			defer os.RemoveAll(dir)
			assert.NoError(t, app.Run(append([]string{"geth", "--" + DataDirFlag.Name, dir}, tc.args...)))
			assert.Equal(t, tc.want, cfg.NoGossip)
		})
	}
}

// Tests that archive nodes index the entire chain by default, while honoring an
// explicitly configured transaction history.
func TestSetTransactionHistory(t *testing.T) {
	t.Parallel()

	var (
		def     = ethconfig.Defaults.TransactionHistory
		uint64p = func(n uint64) *uint64 { return &n }
	)
	tests := []struct {
		name    string
		archive bool
		toml    *uint64 // TransactionHistory from the config file
		legacy  uint64  // TxLookupLimit from the config file
		args    []string
		want    uint64
	}{
		{name: "full node, unset", want: def},
		{name: "full node, flag", args: []string{"--history.transactions=1000"}, want: 1000},
		{name: "full node, config file", toml: uint64p(1000), want: 1000},

		{name: "archive, unset", archive: true, want: 0},
		{name: "archive, flag", archive: true, args: []string{"--history.transactions=250000"}, want: 250000},
		{name: "archive, flag zero", archive: true, args: []string{"--history.transactions=0"}, want: 0},
		{name: "archive, flag default value", archive: true, args: []string{"--history.transactions=2350000"}, want: def},
		{name: "archive, config file", archive: true, toml: uint64p(250000), want: 250000},
		{name: "archive, config file zero", archive: true, toml: uint64p(0), want: 0},
		{name: "archive, flag overrides config file", archive: true, toml: uint64p(250000), args: []string{"--history.transactions=1000"}, want: 1000},
		{name: "archive, legacy config file", archive: true, legacy: 5000, want: 5000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := ethconfig.Defaults
			cfg.NoPruning = tt.archive
			if tt.toml != nil {
				cfg.TransactionHistory = *tt.toml
			}
			if tt.legacy != 0 {
				cfg.TxLookupLimit = tt.legacy
			}
			setTransactionHistory(newTestContext(t, tt.args, TransactionHistoryFlag), &cfg)
			if cfg.TransactionHistory != tt.want {
				t.Fatalf("TransactionHistory = %d, want %d", cfg.TransactionHistory, tt.want)
			}
		})
	}
}

func newTestContext(t *testing.T, args []string, flags ...cli.Flag) *cli.Context {
	t.Helper()

	set := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range flags {
		if err := f.Apply(set); err != nil {
			t.Fatal(err)
		}
	}
	if err := set.Parse(args); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(nil, set, nil)
}
