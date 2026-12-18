//go:build faulty

package core

import (
	"os"
	"strconv"
	"strings"
)

// crashPoint ends the process when HOTSTUFF_CRASH=<point>:<height> names this point, at view zero of that height or of a
// later one: after the safety data is on disk and before the message leaves. The points are "propose" and "commit-vote".
func (c *core) crashPoint(point string, height, view uint64) {
	name, from, ok := strings.Cut(os.Getenv("HOTSTUFF_CRASH"), ":")
	if !ok || name != point || view != 0 {
		return
	}
	if first, err := strconv.ParseUint(from, 10, 64); err != nil || height < first {
		return
	}
	c.logger.Error("HotStuff: crash point", "point", point, "height", height)
	os.Exit(3)
}
