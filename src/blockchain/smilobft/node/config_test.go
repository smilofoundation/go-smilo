// Copyright 2015 The go-ethereum Authors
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

package node

import (
	"bytes"
	"fmt"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/plugin"
	"io/ioutil"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p"
)

// Tests that datadirs can be successfully created, be them manually configured
// ones or automatically generated temporary ones.
func TestDatadirCreation(t *testing.T) {
	// Create a temporary data dir and check that it can be used by a node
	dir, err := ioutil.TempDir("", "")
	if err != nil {
		t.Fatalf("failed to create manual data dir: %v", err)
	}
	defer os.RemoveAll(dir)

	node, err := New(&Config{DataDir: dir})
	if err != nil {
		t.Fatalf("failed to create stack with existing datadir: %v", err)
	}
	if err := node.Close(); err != nil {
		t.Fatalf("failed to close node: %v", err)
	}
	// Generate a long non-existing datadir path and check that it gets created by a node
	dir = filepath.Join(dir, "a", "b", "c", "d", "e", "f")
	node, err = New(&Config{DataDir: dir})
	if err != nil {
		t.Fatalf("failed to create stack with creatable datadir: %v", err)
	}
	if err := node.Close(); err != nil {
		t.Fatalf("failed to close node: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("freshly created datadir not accessible: %v", err)
	}
	// Verify that an impossible datadir fails creation
	file, err := ioutil.TempFile("", "")
	if err != nil {
		t.Fatalf("failed to create temporary file: %v", err)
	}
	defer os.Remove(file.Name())

	dir = filepath.Join(file.Name(), "invalid/path")
	node, err = New(&Config{DataDir: dir})
	if err == nil {
		t.Fatalf("protocol stack created with an invalid datadir")
		if err := node.Close(); err != nil {
			t.Fatalf("failed to close node: %v", err)
		}
	}
}

// Tests that IPC paths are correctly resolved to valid endpoints of different
// platforms.
func TestIPCPathResolution(t *testing.T) {
	var tests = []struct {
		DataDir  string
		IPCPath  string
		Windows  bool
		Endpoint string
	}{
		{"", "", false, ""},
		{"data", "", false, ""},
		{"", "geth.ipc", false, filepath.Join(os.TempDir(), "geth.ipc")},
		{"data", "geth.ipc", false, "data/geth.ipc"},
		{"data", "./geth.ipc", false, "./geth.ipc"},
		{"data", "/geth.ipc", false, "/geth.ipc"},
		{"", "", true, ``},
		{"data", "", true, ``},
		{"", "geth.ipc", true, `\\.\pipe\geth.ipc`},
		{"data", "geth.ipc", true, `\\.\pipe\geth.ipc`},
		{"data", `\\.\pipe\geth.ipc`, true, `\\.\pipe\geth.ipc`},
	}
	for i, test := range tests {
		// Only run when platform/test match
		if (runtime.GOOS == "windows") == test.Windows {
			if endpoint := (&Config{DataDir: test.DataDir, IPCPath: test.IPCPath}).IPCEndpoint(); endpoint != test.Endpoint {
				t.Errorf("test %d: IPC endpoint mismatch: have %s, want %s", i, endpoint, test.Endpoint)
			}
		}
	}
}

// Tests that autonity keys can be correctly created, persisted, loaded and/or made
// ephemeral.
func TestAutonityKeysPersistency(t *testing.T) {
	// Create a temporary folder and make sure no key is present
	dir, err := ioutil.TempDir("", "node-test")
	if err != nil {
		t.Fatalf("failed to create temporary data directory: %v", err)
	}
	defer os.RemoveAll(dir)

	keyfile := filepath.Join(dir, "unit-test", datadirPrivateKey)

	// Configure a node with a preset key and ensure it's not persisted
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("failed to generate one-shot node key: %v", err)
	}

	consensusKey, err := blst.RandKey()
	require.NoError(t, err)

	config := &Config{ConsensusKey: consensusKey, Name: "unit-test", DataDir: dir, P2P: p2p.Config{PrivateKey: key}}
	config.AutonityKeys()
	if _, err := os.Stat(filepath.Join(keyfile)); err == nil {
		t.Fatalf("one-shot node key persisted to data directory")
	}

	// Configure a node with no preset key and ensure it is persisted this time
	config = &Config{Name: "unit-test", DataDir: dir}
	config.AutonityKeys()
	if _, err := os.Stat(keyfile); err != nil {
		t.Fatalf("node key not persisted to data directory: %v", err)
	}
	if _, _, err = autcrypto.LoadAutonityKeys(keyfile); err != nil {
		t.Fatalf("failed to load freshly persisted node key: %v", err)
	}
	blob1, err := ioutil.ReadFile(keyfile)
	if err != nil {
		t.Fatalf("failed to read freshly persisted node key: %v", err)
	}

	// Configure a new node and ensure the previously persisted key is loaded
	config = &Config{Name: "unit-test", DataDir: dir}
	config.AutonityKeys()
	blob2, err := ioutil.ReadFile(filepath.Join(keyfile))
	if err != nil {
		t.Fatalf("failed to read previously persisted node key: %v", err)
	}
	if !bytes.Equal(blob1, blob2) {
		t.Fatalf("persisted node key mismatch: have %x, want %x", blob2, blob1)
	}

	// Configure ephemeral node and ensure no key is dumped locally
	config = &Config{Name: "unit-test", DataDir: ""}
	config.AutonityKeys()
	if _, err := os.Stat(filepath.Join(".", "unit-test", datadirPrivateKey)); err == nil {
		t.Fatalf("ephemeral node key persisted to disk")
	}
}

func TestConfig_ResolvePluginBaseDir_whenPluginFeatureIsDisabled(t *testing.T) {
	testObject := &Config{}

	assert.NoError(t, testObject.ResolvePluginBaseDir())
}

func TestConfig_ResolvePluginBaseDir_whenBaseDirDoesNotExist(t *testing.T) {
	arbitraryBaseDir := path.Join(os.TempDir(), fmt.Sprintf("foo-%d", time.Now().Unix()))
	defer func() {
		_ = os.RemoveAll(arbitraryBaseDir)
	}()
	testObject := &Config{
		Plugins: &plugin.Settings{
			BaseDir: plugin.EnvironmentAwaredValue(arbitraryBaseDir),
		},
	}

	assert.NoError(t, testObject.ResolvePluginBaseDir())
	assert.True(t, common.FileExist(arbitraryBaseDir))
	assert.True(t, path.IsAbs(testObject.Plugins.BaseDir.String()))
}

func TestConfig_ResolvePluginBaseDir_whenBaseDirExists(t *testing.T) {
	arbitraryBaseDir, err := ioutil.TempDir("", "q-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(arbitraryBaseDir)
	}()
	testObject := &Config{
		Plugins: &plugin.Settings{
			BaseDir: plugin.EnvironmentAwaredValue(arbitraryBaseDir),
		},
	}

	assert.NoError(t, testObject.ResolvePluginBaseDir())
	assert.True(t, path.IsAbs(testObject.Plugins.BaseDir.String()))
}

// Quorum
func TestConfig_IsPermissionEnabled_whenTypical(t *testing.T) {
	tmpdir, err := ioutil.TempDir("", "q-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(tmpdir)
	}()
	if err := ioutil.WriteFile(path.Join(tmpdir, params.PERMISSION_MODEL_CONFIG), []byte("foo"), 0644); err != nil {
		t.Fatal(err)
	}
	testObject := &Config{
		EnableNodePermissionFlag: true,
		DataDir:                  tmpdir,
	}

	assert.True(t, testObject.IsPermissionEnabled())
}

// Quorum
func TestConfig_IsPermissionEnabled_whenPermissionedFlagIsFalse(t *testing.T) {
	testObject := &Config{
		EnableNodePermissionFlag: false,
	}

	assert.False(t, testObject.IsPermissionEnabled())
}

// Quorum
func TestConfig_IsPermissionEnabled_whenPermissionConfigIsNotAvailable(t *testing.T) {
	testObject := &Config{
		EnableNodePermissionFlag: true,
		DataDir:                  os.TempDir(),
	}

	assert.False(t, testObject.IsPermissionEnabled())
}

// A node of an earlier release has a node key file in its data directory and nothing else: it keeps its
// identity, and gets a consensus key which is saved with the node key and stays the same.
func TestAutonityKeysOfANodeOfAnEarlierRelease(t *testing.T) {
	dir := t.TempDir()
	instance := filepath.Join(dir, "unit-test")
	require.NoError(t, os.MkdirAll(instance, 0700))
	nodeKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	require.NoError(t, crypto.SaveECDSA(filepath.Join(instance, datadirLegacyPrivateKey), nodeKey))

	config := &Config{Name: "unit-test", DataDir: dir}
	key, consensusKey := config.AutonityKeys()
	require.Equal(t, crypto.FromECDSA(nodeKey), crypto.FromECDSA(key), "the node keeps its identity")
	require.NotNil(t, consensusKey)

	saved, savedConsensusKey, err := autcrypto.LoadAutonityKeys(filepath.Join(instance, datadirPrivateKey))
	require.NoError(t, err, "the keys are saved in the keys file")
	require.Equal(t, crypto.FromECDSA(nodeKey), crypto.FromECDSA(saved))
	require.Equal(t, consensusKey.Marshal(), savedConsensusKey.Marshal())

	// and it is the same key at the next start
	_, again := (&Config{Name: "unit-test", DataDir: dir}).AutonityKeys()
	require.Equal(t, consensusKey.Marshal(), again.Marshal())
}

// --nodekey and --nodekeyhex of the earlier releases give the node key alone. The consensus key is the one saved
// with the same node key, or a new one, which is saved when there is no keys file; the keys file of another node
// is never overwritten.
func TestAutonityKeysOfALoneNodeKey(t *testing.T) {
	nodeKey, err := crypto.GenerateKey()
	require.NoError(t, err)

	t.Run("no data directory: an ephemeral consensus key", func(t *testing.T) {
		config := &Config{Name: "unit-test", P2P: p2p.Config{PrivateKey: nodeKey}}
		key, consensusKey := config.AutonityKeys()
		require.Equal(t, crypto.FromECDSA(nodeKey), crypto.FromECDSA(key))
		require.NotNil(t, consensusKey)
	})

	t.Run("the consensus key is saved and stays the same", func(t *testing.T) {
		dir := t.TempDir()
		_, first := (&Config{Name: "unit-test", DataDir: dir, P2P: p2p.Config{PrivateKey: nodeKey}}).AutonityKeys()
		saved, savedConsensusKey, err := autcrypto.LoadAutonityKeys(filepath.Join(dir, "unit-test", datadirPrivateKey))
		require.NoError(t, err)
		require.Equal(t, crypto.FromECDSA(nodeKey), crypto.FromECDSA(saved))
		require.Equal(t, first.Marshal(), savedConsensusKey.Marshal())

		_, second := (&Config{Name: "unit-test", DataDir: dir, P2P: p2p.Config{PrivateKey: nodeKey}}).AutonityKeys()
		require.Equal(t, first.Marshal(), second.Marshal())
	})

	t.Run("the keys file of another node is not overwritten", func(t *testing.T) {
		dir := t.TempDir()
		keyfile := filepath.Join(dir, "unit-test", datadirPrivateKey)
		require.NoError(t, os.MkdirAll(filepath.Dir(keyfile), 0700))
		otherKey, otherConsensusKey, err := autcrypto.GenAutonityKeys()
		require.NoError(t, err)
		require.NoError(t, autcrypto.SaveAutonityKeys(keyfile, otherKey, otherConsensusKey))
		before, err := ioutil.ReadFile(keyfile)
		require.NoError(t, err)

		key, consensusKey := (&Config{Name: "unit-test", DataDir: dir, P2P: p2p.Config{PrivateKey: nodeKey}}).AutonityKeys()
		require.Equal(t, crypto.FromECDSA(nodeKey), crypto.FromECDSA(key))
		require.NotEqual(t, otherConsensusKey.Marshal(), consensusKey.Marshal(), "the key of the other node is not borrowed")
		after, err := ioutil.ReadFile(keyfile)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
}
