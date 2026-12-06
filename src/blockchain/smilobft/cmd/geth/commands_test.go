package main

import (
	"sort"
	"strings"
	"testing"
)

// The commands which go-smilo ships. A merge of go-ethereum removes commands which go-smilo
// keeps, so the list is written down here. `copydb` is not in it any more: go-ethereum 1.10.2 dropped it
// from the app and go-smilo kept it until 1.10.14, whose downloader (request ids) has no fake peer
// to copy a database through.
func TestAppHasTheCommandsOfGoSmilo(t *testing.T) {
	want := []string{
		"account", "attach", "console", "db", "dump", "dumpconfig", "dumpgenesis",
		"export", "export-preimages", "genOwnershipProof", "genNodeKey", "genAutonityKeys", "import", "import-preimages", "init", "js", "license",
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
