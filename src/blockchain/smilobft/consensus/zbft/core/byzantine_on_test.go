//go:build faulty

package core

import "testing"

func TestByzantineStartsFromTheHeightOfTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		env    string
		height uint64
		want   bool
	}{
		{"", 0, true},
		{"", 7, true},
		{"30", 29, false},
		{"30", 30, true},
		{"30", 31, true},
		{"0", 0, true},
		{"junk", 0, true}, // not a number: the fault is on from the start
		{"-3", 0, true},
	} {
		t.Setenv("ZBFT_BYZANTINE_FROM", tc.env)
		if got := byzantineStarted(tc.height); got != tc.want {
			t.Errorf("from %q at %d: got %v, want %v", tc.env, tc.height, got, tc.want)
		}
	}
}
