package params

import (
	"io/ioutil"
	"path/filepath"
	"regexp"
	"testing"
)

// The last release line of CLAUDE.md names the tag and the Autonity release of this code.
// A release which moves one of the numbers of version.go and not the other, or the list,
// is found here.
func TestVersionNumbersAreTheLastRelease(t *testing.T) {
	data, err := ioutil.ReadFile(filepath.Join("..", "..", "..", "..", "CLAUDE.md"))
	if err != nil {
		t.Skipf("no CLAUDE.md next to the module: %v", err)
	}
	releases := regexp.MustCompile("(?m)^  - `v([0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+)`: Autonity ([0-9]+\\.[0-9]+\\.[0-9]+)").FindAllStringSubmatch(string(data), -1)
	if len(releases) == 0 {
		t.Fatal("CLAUDE.md lists no release")
	}
	last := releases[len(releases)-1]
	if got := SmiloVersion; got != last[1] {
		t.Errorf("params.SmiloVersion is %s, the last release of CLAUDE.md is v%s", got, last[1])
	}
	if got := AutonityVersion; got != last[2] {
		t.Errorf("params.AutonityVersion is %s, the last release of CLAUDE.md is Autonity %s", got, last[2])
	}
}
