package params

import (
	"io/ioutil"
	"path/filepath"
	"regexp"
	"testing"
)

// The last release line of docs/releases.md names the tag of this code, and the last Autonity release line the Autonity
// release of it (a go-ethereum release line moves the tag and leaves the Autonity release as it was).
// A release which moves one of the numbers of version.go and not the other, or the list,
// is found here.
func TestVersionNumbersAreTheLastRelease(t *testing.T) {
	data, err := ioutil.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "releases.md"))
	if err != nil {
		t.Skipf("no docs/releases.md next to the module: %v", err)
	}
	releases := regexp.MustCompile("(?m)^  - `v([0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+)`:").FindAllStringSubmatch(string(data), -1)
	if len(releases) == 0 {
		t.Fatal("docs/releases.md lists no release")
	}
	last := releases[len(releases)-1]
	if got := SmiloVersion; got != last[1] {
		t.Errorf("params.SmiloVersion is %s, the last release of docs/releases.md is v%s", got, last[1])
	}
	autonity := regexp.MustCompile("(?m)^  - `v[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+`: Autonity ([0-9]+\\.[0-9]+\\.[0-9]+)").FindAllStringSubmatch(string(data), -1)
	if len(autonity) == 0 {
		t.Fatal("docs/releases.md lists no Autonity release")
	}
	if got, want := AutonityVersion, autonity[len(autonity)-1][1]; got != want {
		t.Errorf("params.AutonityVersion is %s, the last Autonity release of docs/releases.md is %s", got, want)
	}
}
