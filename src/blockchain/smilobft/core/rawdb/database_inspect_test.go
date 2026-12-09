package rawdb

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// InspectDatabase reads the key space in 256 ranges at the same time (go-ethereum 1.16.3): it has to take every
// range, the start key and the prefix, and to return without a failure.
func TestInspectDatabaseRanges(t *testing.T) {
	db := NewMemoryDatabase()
	defer db.Close()

	// keys of different first bytes, of known and of unknown categories
	for i := 0; i < 256; i += 15 {
		if err := db.Put([]byte{byte(i), 0x01, 0x02}, make([]byte, 10)); err != nil {
			t.Fatal(err)
		}
	}
	WriteCode(db, common.HexToHash("0x01"), []byte{1, 2, 3})
	for _, tc := range []struct {
		name   string
		prefix []byte
		start  []byte
	}{
		{"all", nil, nil},
		{"start", nil, []byte{0x80}},
		{"prefix", []byte{0x2d}, nil},
		{"prefix and start", []byte{0x2d}, []byte{0x01}},
	} {
		if err := InspectDatabase(db, tc.prefix, tc.start); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
