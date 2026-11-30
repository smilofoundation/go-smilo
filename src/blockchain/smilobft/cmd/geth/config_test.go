package main

import (
	"io/ioutil"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeConfig(t *testing.T, content string) string {
	f, err := ioutil.TempFile("", "geth-config-*.toml")
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString(content)
	require.NoError(t, err)
	return f.Name()
}

// dumpconfig of earlier releases wrote a [Dashboard] section. A node must still
// start with such a file, and read the rest of it.
func TestConfigWithRemovedDashboard(t *testing.T) {
	file := writeConfig(t, "[Node]\nDataDir = \"/somewhere\"\n\n[Dashboard]\nHost = \"localhost\"\nPort = 8080\nRefresh = 5000000000\n\n[Ethstats]\nURL = \"a:b@c\"\n")
	defer os.Remove(file)

	var cfg gethConfig
	require.NoError(t, loadConfig(file, &cfg))
	assert.Equal(t, "/somewhere", cfg.Node.DataDir)
	assert.Equal(t, "a:b@c", cfg.Ethstats.URL)
}

// Any other unknown section or field is still refused.
func TestConfigWithUnknownField(t *testing.T) {
	for _, content := range []string{"[Dashbord]\nPort = 1\n", "[Node]\nDashboard = true\n"} {
		file := writeConfig(t, content)
		var cfg gethConfig
		err := loadConfig(file, &cfg)
		os.Remove(file)
		require.Error(t, err, content)
		assert.Contains(t, err.Error(), "is not defined", content)
	}
}
