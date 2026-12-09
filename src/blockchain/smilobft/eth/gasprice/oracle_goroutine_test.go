// Copyright 2021 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package gasprice

import (
	"bytes"
	"runtime/pprof"
	"testing"
	"time"
)

func oracleGoroutines() int {
	var buf bytes.Buffer
	pprof.Lookup("goroutine").WriteTo(&buf, 2)
	return bytes.Count(buf.Bytes(), []byte("gasprice.NewOracle.func"))
}

// The oracle follows the chain head in a goroutine: when the chain stops, its subscription
// ends, and so must the goroutine (a node stopped and started again in one process, as the
// consensus tests do, leaked one for each start).
func TestOracleStopsFollowingTheChainWhenTheSubscriptionEnds(t *testing.T) {
	backend := newTestBackend(t, nil, false)
	before := oracleGoroutines()

	NewOracle(backend, Config{}, nil)
	if have := oracleGoroutines(); have != before+1 {
		t.Fatalf("goroutines of the oracle after it is made: have %d, want %d", have, before+1)
	}
	// ends the subscription of the oracle: the feed closes the Err channel of each
	backend.closeSubscriptions()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if oracleGoroutines() == before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the goroutine of the oracle is still there after its subscription ended")
}
