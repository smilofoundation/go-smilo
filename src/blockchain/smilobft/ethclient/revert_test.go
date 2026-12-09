// Copyright 2024 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package ethclient

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// revertErr is the error of a reverted call as the RPC server returns it: code 3 and the revert data.
type revertErr struct {
	data interface{}
}

func (e revertErr) Error() string          { return "execution reverted" }
func (e revertErr) ErrorCode() int         { return 3 }
func (e revertErr) ErrorData() interface{} { return e.data }

func TestRevertErrorData(t *testing.T) {
	want := []byte{0x08, 0xc3, 0x79, 0xa0}
	if have, ok := RevertErrorData(fmt.Errorf("call: %w", revertErr{data: "0x08c379a0"})); !ok || !bytes.Equal(have, want) {
		t.Fatalf("revert data: have %x (%v), want %x", have, ok, want)
	}
	for name, err := range map[string]error{
		"other error":       errors.New("boom"),
		"data not hex":      revertErr{data: "zz"},
		"data not a string": revertErr{data: 1},
	} {
		if have, ok := RevertErrorData(err); ok || have != nil {
			t.Errorf("%s: have %x (%v), want none", name, have, ok)
		}
	}
}
