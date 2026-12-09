package ethconfig

import (
	"errors"
	"testing"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
)

// Tests that the hash-based state scheme is the default (the config holds none: the scheme of the
// database is used, the hash-based one for an empty database), and that the path-based one is refused.
func TestCheckStateScheme(t *testing.T) {
	if Defaults.StateScheme != "" {
		t.Fatalf("the default state scheme is %q, want none", Defaults.StateScheme)
	}
	if got, err := rawdb.ParseStateScheme(Defaults.StateScheme, rawdb.NewMemoryDatabase()); err != nil || got != rawdb.HashScheme {
		t.Fatalf("the scheme of an empty database is %q, %v, want %q", got, err, rawdb.HashScheme)
	}
	for _, scheme := range []string{"", rawdb.HashScheme} {
		got, err := CheckStateScheme(scheme)
		if err != nil || got != rawdb.HashScheme {
			t.Errorf("scheme %q: got %q, %v, want %q", scheme, got, err, rawdb.HashScheme)
		}
	}
	if _, err := CheckStateScheme(rawdb.PathScheme); !errors.Is(err, ErrPathSchemeNotSupported) {
		t.Errorf("the path scheme is not refused: %v", err)
	}
	if _, err := CheckStateScheme("unknown"); err == nil {
		t.Error("an unknown scheme is not refused")
	}
}
