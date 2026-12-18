//go:build faulty

package core

import (
	"os"
	"strconv"
	"strings"
)

// crashPoint ends the process when QBFT_CRASH=<point>:<height> names the message which is about to be sent, in round zero
// of that height or of a later one: after the safety data is on disk. The points are "preprepare" and "commit".
func (c *core) crashPoint(code, height, round uint64) {
	point := map[uint64]string{msgPreprepare: "preprepare", msgCommit: "commit"}[code]
	name, from, ok := strings.Cut(os.Getenv("QBFT_CRASH"), ":")
	if !ok || point == "" || name != point || round != 0 {
		return
	}
	if first, err := strconv.ParseUint(from, 10, 64); err != nil || height < first {
		return
	}
	c.logger.Error("QBFT: crash point", "point", point, "height", height)
	os.Exit(3)
}
