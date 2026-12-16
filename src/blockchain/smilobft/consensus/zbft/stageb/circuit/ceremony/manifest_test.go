package ceremony

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// miniManifest runs the sealing of the shared mini ceremony through the library (the way the command does) and returns the manifest of a
// ceremony with the one circuit that fits the small domain, and the directory of the transcript.
var (
	sharedM   *Manifest
	sharedMir string
)

// miniManifest is built once (it costs a phase 2 seal) and each test gets its own copy of the transcript directory and the manifest.
func miniManifest(t *testing.T) (*Manifest, string) {
	t.Helper()
	if sharedM == nil {
		sharedM, sharedMir = buildMiniManifest(t)
	}
	dir := t.TempDir()
	entries, err := os.ReadDir(sharedMir)
	require.NoError(t, err)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(sharedMir, e.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, e.Name()), raw, 0o644))
	}
	var m Manifest
	raw, err := json.Marshal(sharedM)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &m))
	return &m, dir
}

func buildMiniManifest(t *testing.T) (*Manifest, string) {
	t.Helper()
	r := sharedRun(t)
	dir, err := os.MkdirTemp(sharedDir, "manifest")
	require.NoError(t, err)
	for _, f := range append(append([]string{}, r.p1...), r.p2...) { // the transcript: copies of the files, as a coordinator publishes them
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.Base(f)), raw, 0o644))
	}
	var local1 []string
	for _, f := range r.p1 {
		local1 = append(local1, filepath.Join(dir, filepath.Base(f)))
	}
	p1, err := SealPhase1Into(dir, local1, testN, beacon1)
	require.NoError(t, err)
	var local2 []string
	for _, f := range r.p2 {
		local2 = append(local2, filepath.Join(dir, filepath.Base(f)))
	}
	rec, err := Finish(dir, "..", "deposit", filepath.Join(dir, "commons.bin"), p1, local2, beacon2)
	require.NoError(t, err)
	m := &Manifest{Version: 1, N: testN, Phase1: *p1, Circuits: []CircuitRecord{*rec}}
	return m, dir
}

func TestCheckRunsTheCeremonyAgain(t *testing.T) {
	m, dir := miniManifest(t)
	opt := CheckOptions{AllowSmall: true, SourceDir: ".."}
	blobs, err := check(m, dir, opt, []string{"deposit"})
	require.NoError(t, err)
	r := sharedRun(t)
	want, err := NodeVK(r.keys.VK)
	require.NoError(t, err)
	require.Equal(t, [][]byte{want}, blobs)
	require.Equal(t, hex.EncodeToString(want), m.Circuits[0].NodeVK)
	require.Equal(t, 1789, m.Circuits[0].Constraints)
	require.True(t, fileExists(filepath.Join(dir, "deposit.pk")))
	require.True(t, fileExists(filepath.Join(dir, "deposit.nodevk")))

	// a ceremony of a small domain is not a chain's
	_, err = check(m, dir, CheckOptions{SourceDir: ".."}, []string{"deposit"})
	require.ErrorContains(t, err, "domain size")

	// the manifest names five circuits
	_, err = Check(m, dir, opt)
	require.ErrorContains(t, err, "circuits")

	// the manifest survives its file
	path := filepath.Join(dir, "manifest.json")
	require.NoError(t, WriteManifest(path, m))
	back, err := ReadManifest(path)
	require.NoError(t, err)
	require.Equal(t, m, back)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestCheckRefusesWhatTheManifestDoesNotSay(t *testing.T) {
	opt := CheckOptions{AllowSmall: true, SourceDir: ".."}
	mutate := func(name string, f func(m *Manifest, dir string), want string) {
		m, dir := miniManifest(t)
		f(m, dir)
		_, err := check(m, dir, opt, []string{"deposit"})
		require.Error(t, err, name)
		require.ErrorContains(t, err, want, name)
	}
	mutate("a file changed after the manifest", func(m *Manifest, dir string) {
		path := filepath.Join(dir, m.Circuits[0].Files[1].Name)
		raw, _ := os.ReadFile(path)
		raw[len(raw)/3] ^= 1
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}, "hash")
	mutate("a phase 1 file changed", func(m *Manifest, dir string) {
		path := filepath.Join(dir, m.Phase1.Files[0].Name)
		raw, _ := os.ReadFile(path)
		raw[len(raw)/3] ^= 1
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}, "hash")
	mutate("a key the ceremony did not make", func(m *Manifest, dir string) {
		k := []byte(m.Circuits[0].NodeVK)
		if k[10] == '0' {
			k[10] = '1'
		} else {
			k[10] = '0'
		}
		m.Circuits[0].NodeVK = string(k)
	}, "not the one the manifest names")
	mutate("sources which are not the ones the keys were made for", func(m *Manifest, dir string) {
		m.Circuits[0].Pin = strings.Repeat("0", 64)
	}, "sources")
	mutate("another constraint system", func(m *Manifest, dir string) {
		m.Circuits[0].R1CS = strings.Repeat("0", 64)
	}, "compiles")
	mutate("one beacon for both phases", func(m *Manifest, dir string) {
		m.Circuits[0].Beacon = m.Phase1.Beacon
	}, "differ")
	mutate("a short beacon", func(m *Manifest, dir string) {
		m.Circuits[0].Beacon = "abcd"
	}, "beacon")
	mutate("a circuit out of order", func(m *Manifest, dir string) {
		m.Circuits[0].Name = "exit"
	}, "order")
	mutate("a file named with a path out of the directory", func(m *Manifest, dir string) {
		m.Phase1.Files[0].Name = "../../../../../../etc/passwd" // only the last element is used, inside the directory: there is no such file
	}, "passwd")
}

func TestFinishRefusesAnotherCommonsAndTheSameBeacon(t *testing.T) {
	m, dir := miniManifest(t)
	p1 := m.Phase1
	r := sharedRun(t)
	var files []string
	for _, f := range m.Circuits[0].Files {
		files = append(files, filepath.Join(dir, f.Name))
	}
	// another commons file than the one phase 1 sealed
	other := t.TempDir()
	_, otherCommons := phase1(t, other, 1, testN)
	otherPath := filepath.Join(other, "commons.bin")
	require.NoError(t, WriteCommons(otherPath, otherCommons))
	_, err := Finish(t.TempDir(), "..", "deposit", otherPath, &p1, files, beacon2)
	require.ErrorContains(t, err, "not the one phase 1 sealed")
	// the beacon of phase 1 again
	b1, _ := hex.DecodeString(p1.Beacon)
	_, err = Finish(t.TempDir(), "..", "deposit", filepath.Join(dir, "commons.bin"), &p1, files, b1)
	require.ErrorIs(t, err, ErrSameBeacon)
	_ = r
}

func TestGenesisKeysAreTheKeysOfTheirOwnCircuit(t *testing.T) {
	// five distinct blobs: the shape of the key does not tell the circuit (exit and unshield have the same number of inputs)
	var blobs [][]byte
	for i := range circuit.Specs {
		blobs = append(blobs, bytes.Repeat([]byte{byte(i + 1)}, 40))
	}
	keys, err := GenesisKeys(blobs)
	require.NoError(t, err)
	require.Len(t, keys, 5)
	genesis := func(k map[string]string) []byte {
		raw, err := json.Marshal(map[string]interface{}{"config": map[string]interface{}{"zbft": map[string]interface{}{"stage-b": map[string]interface{}{"keys": k}}}})
		require.NoError(t, err)
		return raw
	}
	require.NoError(t, CheckGenesis(genesis(keys), blobs))

	swapped := map[string]string{}
	for k, v := range keys {
		swapped[k] = v
	}
	swapped["exit"], swapped["unshield"] = keys["unshield"], keys["exit"]
	err = CheckGenesis(genesis(swapped), blobs)
	require.ErrorContains(t, err, "exit")

	missing := map[string]string{}
	for k, v := range keys {
		if k != "bond" {
			missing[k] = v
		}
	}
	require.Error(t, CheckGenesis(genesis(missing), blobs))
	require.Error(t, CheckGenesis([]byte("{"), blobs))
	_, err = GenesisKeys(blobs[:4])
	require.Error(t, err)
	// the order of the keys of the node is the order of the circuits
	require.Equal(t, []string{"register", "deposit", "exit", "bond", "unshield"}, chainCircuits())
}

// A file of the manifest is read from the transcript directory by its last name element, whatever directories its name says: a manifest
// cannot make the check read a file elsewhere (here the directories of the names do not exist, and the check still reads the transcript).
func TestCheckReadsOnlyTheTranscriptDirectory(t *testing.T) {
	m, dir := miniManifest(t)
	m.Phase1.Files[0].Name = "../../no/such/directory/" + filepath.Base(m.Phase1.Files[0].Name)
	m.Circuits[0].Files[0].Name = "/nowhere/" + filepath.Base(m.Circuits[0].Files[0].Name)
	_, err := check(m, dir, CheckOptions{AllowSmall: true, SourceDir: ".."}, []string{"deposit"})
	require.NoError(t, err)
}

// check makes again and compares everything the manifest names, not only the files and the node keys: the commons, the proving key (the
// file the wallet reads), the hash of the node key, the number of constraints; and a party can demand to find its file in the chain.
func TestCheckComparesEverythingTheManifestNames(t *testing.T) {
	opt := CheckOptions{AllowSmall: true, SourceDir: ".."}
	mutate := func(name string, f func(m *Manifest, dir string), want string) {
		m, dir := miniManifest(t)
		f(m, dir)
		_, err := check(m, dir, opt, []string{"deposit"})
		require.Error(t, err, name)
		require.ErrorContains(t, err, want, name)
	}
	other := strings.Repeat("0", 64)
	mutate("commons hash", func(m *Manifest, dir string) { m.Phase1.Commons.SHA256 = other }, "commons")
	mutate("proving key hash", func(m *Manifest, dir string) { m.Circuits[0].PK.SHA256 = other }, "proving key")
	mutate("key hash", func(m *Manifest, dir string) { m.Circuits[0].NodeVKHash = other }, "hash the manifest names")
	mutate("constraints", func(m *Manifest, dir string) { m.Circuits[0].Constraints++ }, "constraints")
	mutate("a proving key file which is not the one the chain makes", func(m *Manifest, dir string) {
		path := filepath.Join(dir, m.Circuits[0].PK.Name)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		raw[len(raw)/2] ^= 1
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}, "proving key")
	mutate("a commons file which is not the one the chain makes", func(m *Manifest, dir string) {
		path := filepath.Join(dir, m.Phase1.Commons.Name)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		raw[len(raw)/2] ^= 1
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}, "commons")

	// parties
	m, dir := miniManifest(t)
	_, err := check(m, dir, CheckOptions{AllowSmall: true, SourceDir: "..", MinParties: len(m.Phase1.Files) + 1}, []string{"deposit"})
	require.ErrorContains(t, err, "at least")
	_, err = check(m, dir, CheckOptions{AllowSmall: true, SourceDir: "..", MinParties: len(m.Circuits[0].Files) + 1}, []string{"deposit"})
	require.ErrorContains(t, err, "at least")
	// a party finds its own file; a file which is not in the chain is refused
	mine := m.Circuits[0].Files[1].SHA256
	_, err = check(m, dir, CheckOptions{AllowSmall: true, SourceDir: "..", Expect: []string{strings.ToUpper(mine), m.Phase1.Files[0].SHA256}}, []string{"deposit"})
	require.NoError(t, err)
	_, err = check(m, dir, CheckOptions{AllowSmall: true, SourceDir: "..", Expect: []string{other}}, []string{"deposit"})
	require.ErrorContains(t, err, "no file of the transcript")

	// a file of the ceremony is never written over
	path := filepath.Join(t.TempDir(), "manifest.json")
	require.NoError(t, WriteManifest(path, m))
	require.Error(t, WriteManifest(path, m))
}
