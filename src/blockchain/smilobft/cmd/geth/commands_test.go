package main

import (
	"sort"
	"strings"
	"testing"
)

// The commands which go-smilo ships. A merge of go-ethereum removes commands which go-smilo
// keeps (go-ethereum 1.10.2 dropped `copydb` from the list of the app, and the merge took
// that without a conflict), so the list is written down here.
func TestAppHasTheCommandsOfGoSmilo(t *testing.T) {
	want := []string{
		"account", "attach", "console", "copydb", "db", "dump", "dumpconfig", "dumpgenesis",
		"export", "export-preimages", "import", "import-preimages", "init", "js", "license",
		"makecache", "makedag", "removedb", "show-deprecated-flags", "snapshot", "version", "wallet",
	}
	have := map[string]bool{}
	for _, command := range app.Commands {
		have[command.Name] = true
	}
	var missing []string
	for _, name := range want {
		if !have[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("commands missing from the app: %s", strings.Join(missing, ", "))
	}
}
