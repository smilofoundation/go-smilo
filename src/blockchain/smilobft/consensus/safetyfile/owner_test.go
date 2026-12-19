package safetyfile

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

func TestOwner(t *testing.T) {
	owner := Owner{Genesis: common.Hash{1}, Validator: common.Address{2}}
	content := Wrap(owner, []byte("data"))
	for _, c := range []struct {
		name string
		o    Owner
		ours bool
	}{
		{"the owner", owner, true},
		{"a genesis which is not known", Owner{Validator: owner.Validator}, true},
		{"another chain", Owner{Genesis: common.Hash{9}, Validator: owner.Validator}, false},
		{"another key", Owner{Genesis: owner.Genesis, Validator: common.Address{9}}, false},
	} {
		data, ours := Unwrap(c.o, content)
		if ours != c.ours || (ours && string(data) != "data") || (!ours && data != nil) {
			t.Errorf("%s: %q %v", c.name, data, ours)
		}
	}
	// written without a genesis: of any chain, of this key
	if data, ours := Unwrap(owner, Wrap(Owner{Validator: owner.Validator}, []byte("x"))); !ours || string(data) != "x" {
		t.Errorf("no genesis: %q %v", data, ours)
	}
	// the records of the releases before are lists: of a list and more, or of numbers
	for _, record := range []interface{}{
		[]interface{}{[]interface{}{uint64(1), uint64(2)}, []interface{}{}},
		[]interface{}{uint64(7), uint64(8), uint64(9), []byte{}},
		[]interface{}{uint64(7), uint64(8), uint64(9), []interface{}{}, uint64(1)},
	} {
		bare, err := rlp.EncodeToBytes(record)
		if err != nil {
			t.Fatal(err)
		}
		if data, ours := Unwrap(owner, bare); !ours || !bytes.Equal(data, bare) {
			t.Errorf("%v: %x %v", record, data, ours)
		}
	}
	for _, junk := range [][]byte{nil, {}, {1, 2, 3}} {
		if data, ours := Unwrap(owner, junk); !ours || !bytes.Equal(data, junk) {
			t.Errorf("junk %x: %x %v", junk, data, ours)
		}
	}
}
