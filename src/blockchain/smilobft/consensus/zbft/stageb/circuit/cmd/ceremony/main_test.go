package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The command line over a small ceremony (the deposit circuit at the domain 2^11): the steps a coordinator and its contributors run, in
// the order of the runbook. The manifest of five circuits is tested through the library (and through the full ceremony by hand).
func TestCommandLineCeremonyOfOneCircuit(t *testing.T) {
	dir := t.TempDir()
	t.Chdir("../..") // the tool runs in the directory of the circuits: the keys carry the hash of their sources
	f := func(name string) string { return filepath.Join(dir, name) }
	runOK := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		require.NoError(t, run(args, &out), strings.Join(args, " "))
		return out.String()
	}
	b1 := strings.Repeat("11", 32)
	b2 := strings.Repeat("22", 32)

	runOK("phase1-init", "-n", "2048", "-out", f("p1-0"))
	runOK("phase1-contribute", "-n", "2048", "-in", f("p1-0"), "-out", f("p1-1"))
	runOK("phase1-contribute", "-n", "2048", "-in", f("p1-1"), "-prev", f("p1-0"), "-out", f("p1-2"))
	out := runOK("phase1-seal", "-n", "2048", "-files", f("p1-1")+","+f("p1-2"), "-beacon", b1, "-dir", dir)
	require.Contains(t, out, "commons ")

	runOK("phase2-init", "-n", "2048", "-circuit", "deposit", "-commons", f("commons.bin"), "-out", f("d-0"))
	runOK("phase2-contribute", "-n", "2048", "-circuit", "deposit", "-commons", f("commons.bin"), "-in", f("d-0"), "-out", f("d-1"))
	runOK("phase2-contribute", "-n", "2048", "-circuit", "deposit", "-commons", f("commons.bin"), "-in", f("d-1"), "-out", f("d-2"))
	out = runOK("phase2-finish", "-circuit", "deposit", "-commons", f("commons.bin"), "-phase1", f("phase1.json"), "-files", f("d-1")+","+f("d-2"), "-beacon", b2, "-dir", dir)
	require.Contains(t, out, "deposit: 1789 constraints")

	// refusals through the command line
	var sink bytes.Buffer
	require.Error(t, run(nil, &sink))
	require.Error(t, run([]string{"nothing"}, &sink))
	require.Error(t, run([]string{"phase1-init", "-n", "3000", "-out", f("x")}, &sink), "a domain size which is not a power of two")
	require.Error(t, run([]string{"phase1-init", "-out", f("p1-0")}, &sink), "a file of the transcript is never overwritten")
	require.Error(t, run([]string{"phase1-seal", "-n", "2048", "-files", f("p1-1"), "-beacon", "abcd", "-dir", dir}, &sink), "a short beacon")
	require.Error(t, run([]string{"phase2-finish", "-circuit", "deposit", "-commons", f("commons.bin"), "-phase1", f("phase1.json"), "-files", f("d-1"), "-beacon", b1, "-dir", dir}, &sink), "the beacon of phase 1 again")
	require.Error(t, run([]string{"phase1-contribute", "-n", "2048", "-in", f("p1-2"), "-prev", f("p1-0"), "-out", f("p1-bad")}, &sink), "the step before does not follow")
	require.Error(t, run([]string{"manifest", "-dir", dir, "-out", f("m.json")}, &sink), "a manifest of a ceremony which has one circuit")
	require.Error(t, run([]string{"check", "-manifest", f("missing.json")}, &sink))
	require.Error(t, run([]string{"phase1-init", "-bogus"}, &sink))
}
