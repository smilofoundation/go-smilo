package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A config file written by an earlier release has to load: a node must not stop
// on an upgrade because a setting was renamed or removed. Add the file of a
// release when it writes something new.
func TestConfigOfEarlierRelease(t *testing.T) {
	files, err := filepath.Glob("testdata/config-v*.toml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		cfg := gethConfig{Node: defaultNodeConfig()}
		assert.NoError(t, loadConfig(file, &cfg), file)
		assert.Equal(t, "", cfg.Node.ExternalSigner, file)
	}
}

// Up to v1.9.14.0 the external signer's key was "omitempty". It still names it,
// and is not written any more.
func TestConfigOldExternalSigner(t *testing.T) {
	dir, err := ioutil.TempDir("", "config")
	require.NoError(t, err)
	defer os.RemoveAll(dir)

	for _, c := range []struct{ config, signer string }{
		{"[Node]\nomitempty = \"http://old\"\n", "http://old"},
		{"[Node]\nomitempty = \"http://old\"\nExternalSigner = \"http://new\"\n", "http://new"},
		{"[Node]\nExternalSigner = \"http://new\"\n", "http://new"},
	} {
		file := filepath.Join(dir, "config.toml")
		require.NoError(t, ioutil.WriteFile(file, []byte(c.config), 0600))
		cfg := gethConfig{Node: defaultNodeConfig()}
		require.NoError(t, loadConfig(file, &cfg), c.config)
		assert.Equal(t, c.signer, cfg.Node.ExternalSigner, c.config)

		written, err := tomlSettings.Marshal(&cfg.Node)
		require.NoError(t, err)
		assert.NotContains(t, string(written), "omitempty")
		assert.Contains(t, string(written), "ExternalSigner = \""+c.signer+"\"")
	}
}
