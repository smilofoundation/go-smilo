package debug

import (
	"flag"
	"runtime"
	"testing"

	"github.com/urfave/cli/v2"
)

// The old name of a profiling flag still sets its value, and the new name wins.
func TestOldMemprofilerateFlag(t *testing.T) {
	before := runtime.MemProfileRate
	defer func() { runtime.MemProfileRate = before }()

	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"--memprofilerate", "1234"}, 1234},
		{[]string{"--memprofilerate", "1234", "--pprof.memprofilerate", "99"}, 99},
		{[]string{"--pprof.memprofilerate", "99"}, 99},
	} {
		set := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, f := range append(append([]cli.Flag{}, Flags...), DeprecatedFlags...) {
			f.Apply(set)
		}
		if err := set.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if err := Setup(cli.NewContext(cli.NewApp(), set, nil)); err != nil {
			t.Fatal(err)
		}
		if runtime.MemProfileRate != c.want {
			t.Errorf("%v: rate %d, want %d", c.args, runtime.MemProfileRate, c.want)
		}
	}
}
