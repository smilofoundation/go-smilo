package rpc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A null for a required (non-pointer) argument is a missing value, a null for
// a pointer argument is nil.
func TestParsePositionalArgumentsNull(t *testing.T) {
	var (
		tInt = reflect.TypeOf(0)
		tPtr = reflect.TypeOf((*int)(nil))
	)
	tests := []struct {
		name  string
		raw   string
		types []reflect.Type
		err   string
	}{
		{"null into a value", `[null]`, []reflect.Type{tInt}, "missing value for required argument 0"},
		{"null into a pointer", `[1, null]`, []reflect.Type{tInt, tPtr}, ""},
		{"value", `[3]`, []reflect.Type{tInt}, ""},
		{"wrong type", `["x"]`, []reflect.Type{tInt}, "invalid argument 0"},
	}
	for _, tc := range tests {
		_, err := parsePositionalArguments(json.RawMessage(tc.raw), tc.types)
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.err)
		}
	}
}
