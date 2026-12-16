package ceremony

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	circuit "go-smilo-stageb-circuit"
)

// FileRef names a file of the transcript and its SHA-256.
type FileRef struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// Phase1Record is what the sealing of phase 1 fixed.
type Phase1Record struct {
	N       uint64    `json:"n"`
	Beacon  string    `json:"beacon"` // hex
	Files   []FileRef `json:"files"`  // the contributions, in order
	Commons FileRef   `json:"commons"`
}

// CircuitRecord is what the sealing of phase 2 of a circuit fixed.
type CircuitRecord struct {
	Name        string    `json:"name"`
	Pin         string    `json:"pin"`    // SHA-256 of the sources of the circuit (circuit.Pin): the sources the keys were made for
	R1CS        string    `json:"r1cs"`   // SHA-256 of the compiled constraint system
	Beacon      string    `json:"beacon"` // hex
	Files       []FileRef `json:"files"`  // the contributions, in order
	Constraints int       `json:"constraints"`
	NodeVK      string    `json:"nodevk"` // hex of the key as the genesis holds it
	NodeVKHash  string    `json:"nodevkSha256"`
	PK          FileRef   `json:"pk"`
}

// Manifest is the record of a ceremony, published with its transcript. It is the one file a third party reads to know what to check.
type Manifest struct {
	Version  int             `json:"version"`
	Go       string          `json:"go"`
	Gnark    string          `json:"gnark"`
	N        uint64          `json:"n"`
	Phase1   Phase1Record    `json:"phase1"`
	Circuits []CircuitRecord `json:"circuits"`
}

func ref(dir, path string) (FileRef, error) {
	h, err := SHA256(path)
	if err != nil {
		return FileRef{}, err
	}
	return FileRef{Name: filepath.Base(path), SHA256: h}, nil
}

func refs(files []string) ([]FileRef, error) {
	var out []FileRef
	for _, f := range files {
		r, err := ref("", f)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// SealPhase1Into verifies phase 1, writes the commons into dir (commons.bin) and returns the record of it.
func SealPhase1Into(dir string, files []string, n uint64, beacon []byte) (*Phase1Record, error) {
	commons, err := SealPhase1(files, n, beacon)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "commons.bin")
	if err := WriteCommons(path, &commons); err != nil {
		return nil, err
	}
	rec := &Phase1Record{N: n, Beacon: hex.EncodeToString(beacon)}
	if rec.Files, err = refs(files); err != nil {
		return nil, err
	}
	if rec.Commons, err = ref(dir, path); err != nil {
		return nil, err
	}
	return rec, nil
}

// Finish verifies the phase 2 chain of a circuit, seals it and writes <name>.pk and <name>.nodevk into dir. It checks the commons
// against the record of phase 1 first, and the two beacons for being different. srcDir is the directory of the sources of the circuits.
func Finish(dir, srcDir, name, commonsPath string, p1 *Phase1Record, files []string, beacon2 []byte) (*CircuitRecord, error) {
	beacon1, err := hex.DecodeString(p1.Beacon)
	if err != nil {
		return nil, err
	}
	if h, err := SHA256(commonsPath); err != nil || h != p1.Commons.SHA256 {
		return nil, errors.New("ceremony: the commons file is not the one phase 1 sealed")
	}
	commons, err := ReadCommons(commonsPath, p1.N)
	if err != nil {
		return nil, err
	}
	c, err := Compile(name)
	if err != nil {
		return nil, err
	}
	keys, err := SealPhase2(c, commons, files, beacon1, beacon2)
	if err != nil {
		return nil, err
	}
	blob, err := NodeVK(keys.VK)
	if err != nil {
		return nil, err
	}
	pkPath := filepath.Join(dir, name+".pk")
	if err := writeTo(pkPath, keys.PK); err != nil {
		return nil, err
	}
	if err := WriteFileNew(filepath.Join(dir, name+".nodevk"), []byte(hex.EncodeToString(blob)+"\n")); err != nil {
		return nil, err
	}
	pin, err := circuit.Pin(srcDir, c.Spec.Files)
	if err != nil {
		return nil, err
	}
	rec := &CircuitRecord{Name: name, Pin: pin, R1CS: c.Sha256, Beacon: hex.EncodeToString(beacon2), Constraints: c.R1CS.GetNbConstraints(), NodeVK: hex.EncodeToString(blob)}
	sum := sha256.Sum256(blob)
	rec.NodeVKHash = hex.EncodeToString(sum[:])
	if rec.Files, err = refs(files); err != nil {
		return nil, err
	}
	if rec.PK, err = ref(dir, pkPath); err != nil {
		return nil, err
	}
	return rec, nil
}

// NewManifest puts the records together. It refuses a ceremony which has not all five circuits, or whose circuits do not agree with the
// phase 1 on its beacon (two beacons which are the same would let the last contributor of phase 2 know the beacon beforehand).
func NewManifest(p1 *Phase1Record, circuits []CircuitRecord) (*Manifest, error) {
	m := &Manifest{Version: 1, N: p1.N, Phase1: *p1, Circuits: circuits}
	if bi, ok := debug.ReadBuildInfo(); ok {
		m.Go = bi.GoVersion
		for _, d := range bi.Deps {
			if d.Path == "github.com/consensys/gnark" {
				m.Gnark = d.Version
			}
		}
	}
	return m, m.sane(chainCircuits())
}

// chainCircuits are the names of the five circuits, in the order of the keys of the node.
func chainCircuits() []string {
	var out []string
	for _, s := range circuit.Specs {
		out = append(out, s.Name)
	}
	return out
}

func (m *Manifest) sane(names []string) error {
	if len(m.Circuits) != len(names) {
		return fmt.Errorf("ceremony: the manifest has %d circuits, the chain has %d", len(m.Circuits), len(names))
	}
	for i, name := range names {
		if m.Circuits[i].Name != name {
			return fmt.Errorf("ceremony: circuit %d is %q, the order of the keys of the node has %q", i, m.Circuits[i].Name, name)
		}
		if m.Circuits[i].Beacon == m.Phase1.Beacon {
			return ErrSameBeacon
		}
		b, err := hex.DecodeString(m.Circuits[i].Beacon)
		if err != nil || len(b) < MinBeacon {
			return ErrBeacon
		}
	}
	return nil
}

// WriteManifest writes the manifest as JSON.
func WriteManifest(path string, m *Manifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileNew(path, append(raw, '\n'))
}

// ReadManifest reads a manifest.
func ReadManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// CheckOptions say what Check requires beyond the cryptography.
type CheckOptions struct {
	// AllowSmall accepts a domain size below DomainSize (a test ceremony). A chain's ceremony is never small.
	AllowSmall bool
	// SourceDir is the directory of the sources of the circuits (the module); empty: the working directory.
	SourceDir string
	// MinParties is the least number of contributions phase 1 and each phase 2 must have (0: one, which is no ceremony of parties but
	// a setup by one person who knows the secret; the command line asks for two).
	MinParties int
	// Expect are hashes of files which parties published: each must be a file of the transcript, so that a party finds its own
	// contribution in the chain (a coordinator who left one out is found out).
	Expect []string
}

// Check runs the whole ceremony again from its transcript, which is in dir: it verifies phase 1 from the empty start, seals it, verifies
// phase 2 of each circuit compiled from the sources in the tree, seals it and compares every key with the manifest. It refuses a file
// whose hash is not the manifest's, a beacon too short or repeated, a domain size which is not the chain's, and keys made for sources
// other than the ones in the tree (the pin). It returns the five keys, the blobs of the genesis.
func Check(m *Manifest, dir string, opt CheckOptions) ([][]byte, error) {
	return check(m, dir, opt, chainCircuits())
}

func check(m *Manifest, dir string, opt CheckOptions, names []string) ([][]byte, error) {
	if err := m.sane(names); err != nil {
		return nil, err
	}
	if m.N != DomainSize && !opt.AllowSmall {
		return nil, fmt.Errorf("ceremony: the domain size is %d, a chain's ceremony is %d", m.N, DomainSize)
	}
	if m.Version != 1 {
		return nil, fmt.Errorf("ceremony: manifest version %d", m.Version)
	}
	for _, e := range opt.Expect {
		if !m.holds(strings.ToLower(strings.TrimSpace(e))) {
			return nil, fmt.Errorf("ceremony: no file of the transcript has the hash %s", e)
		}
	}
	if len(m.Phase1.Files) < opt.MinParties {
		return nil, fmt.Errorf("ceremony: phase 1 has %d contributions, at least %d are required", len(m.Phase1.Files), opt.MinParties)
	}
	for _, rec := range m.Circuits {
		if len(rec.Files) < opt.MinParties {
			return nil, fmt.Errorf("ceremony: phase 2 of %s has %d contributions, at least %d are required", rec.Name, len(rec.Files), opt.MinParties)
		}
	}
	paths := func(rs []FileRef) ([]string, error) {
		var out []string
		for _, r := range rs {
			p := filepath.Join(dir, filepath.Base(r.Name)) // never a path out of the transcript directory
			h, err := SHA256(p)
			if err != nil {
				return nil, err
			}
			if h != r.SHA256 {
				return nil, fmt.Errorf("ceremony: %s has the hash %s, the manifest says %s", r.Name, h, r.SHA256)
			}
			out = append(out, p)
		}
		return out, nil
	}
	b1, err := hex.DecodeString(m.Phase1.Beacon)
	if err != nil {
		return nil, err
	}
	p1files, err := paths(m.Phase1.Files)
	if err != nil {
		return nil, err
	}
	commons, err := SealPhase1(p1files, m.N, b1)
	if err != nil {
		return nil, fmt.Errorf("phase 1: %w", err)
	}
	// the commons file is made again from the chain and must be the file the manifest names (and the published copy, if there is one)
	if err := m.sameFile(dir, m.Phase1.Commons, &commons, "the commons of phase 1"); err != nil {
		return nil, err
	}
	if opt.SourceDir == "" {
		opt.SourceDir = "."
	}
	var blobs [][]byte
	for _, rec := range m.Circuits {
		files, err := paths(rec.Files)
		if err != nil {
			return nil, err
		}
		b2, err := hex.DecodeString(rec.Beacon)
		if err != nil {
			return nil, err
		}
		c, err := Compile(rec.Name)
		if err != nil {
			return nil, err
		}
		if c.Sha256 != rec.R1CS {
			return nil, fmt.Errorf("ceremony: %s compiles to %s here, the ceremony was run for %s (other sources or another gnark)", rec.Name, c.Sha256, rec.R1CS)
		}
		pin, err := circuit.Pin(opt.SourceDir, c.Spec.Files)
		if err != nil {
			return nil, err
		}
		if pin != rec.Pin {
			return nil, fmt.Errorf("ceremony: the sources of %s are not the ones the keys were made for", rec.Name)
		}
		keys, err := SealPhase2(c, &commons, files, b1, b2)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rec.Name, err)
		}
		blob, err := NodeVK(keys.VK)
		if err != nil {
			return nil, err
		}
		if hex.EncodeToString(blob) != strings.ToLower(rec.NodeVK) {
			return nil, fmt.Errorf("ceremony: the key of %s is not the one the manifest names", rec.Name)
		}
		sum := sha256.Sum256(blob)
		if rec.NodeVKHash != hex.EncodeToString(sum[:]) {
			return nil, fmt.Errorf("ceremony: the hash the manifest names for the key of %s is not the key's", rec.Name)
		}
		if rec.Constraints != c.R1CS.GetNbConstraints() {
			return nil, fmt.Errorf("ceremony: %s has %d constraints, the manifest says %d", rec.Name, c.R1CS.GetNbConstraints(), rec.Constraints)
		}
		// the proving key is made again from the chain; the one the wallet reads (the published file, if it is in dir) must be it
		if err := m.sameFile(dir, rec.PK, keys.PK, "the proving key of "+rec.Name); err != nil {
			return nil, err
		}
		blobs = append(blobs, blob)
	}
	return blobs, nil
}

// holds says whether a file of the transcript has this hash.
func (m *Manifest) holds(h string) bool {
	for _, f := range m.Phase1.Files {
		if f.SHA256 == h {
			return true
		}
	}
	for _, c := range m.Circuits {
		for _, f := range c.Files {
			if f.SHA256 == h {
				return true
			}
		}
	}
	return false
}

// sameFile compares what the ceremony made (v, serialised) with the hash the manifest names, and the published file of that name, if
// dir has one, with the same hash.
func (m *Manifest) sameFile(dir string, want FileRef, v io.WriterTo, what string) error {
	h := sha256.New()
	if _, err := v.WriteTo(h); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.SHA256 {
		return fmt.Errorf("ceremony: %s made from the chain has the hash %s, the manifest says %s", what, got, want.SHA256)
	}
	p := filepath.Join(dir, filepath.Base(want.Name))
	if _, err := os.Stat(p); err == nil {
		got, err := SHA256(p)
		if err != nil {
			return err
		}
		if got != want.SHA256 {
			return fmt.Errorf("ceremony: the file %s (%s) has the hash %s, the manifest says %s", want.Name, what, got, want.SHA256)
		}
	}
	return nil
}

// CheckGenesis compares the five keys of a genesis (the `stage-b` section: register, deposit, exit, bond, unshield, in this order) with
// the keys a ceremony made: each must be the key of its own circuit, not one of the same shape (exit and unshield have the same number
// of public inputs).
func CheckGenesis(genesis []byte, blobs [][]byte) error {
	var doc struct {
		Config struct {
			ZBFT struct {
				StageB struct {
					Keys map[string]string `json:"keys"`
				} `json:"stage-b"`
			} `json:"zbft"`
		} `json:"config"`
	}
	if err := json.Unmarshal(genesis, &doc); err != nil {
		return err
	}
	keys := doc.Config.ZBFT.StageB.Keys
	if len(keys) != len(circuit.Specs) || len(blobs) != len(circuit.Specs) {
		return fmt.Errorf("ceremony: the genesis has %d keys, the ceremony %d, the chain %d", len(keys), len(blobs), len(circuit.Specs))
	}
	for i, s := range circuit.Specs {
		got, err := hex.DecodeString(trim0x(keys[s.Name]))
		if err != nil {
			return fmt.Errorf("ceremony: the genesis key %s: %w", s.Name, err)
		}
		if !bytes.Equal(got, blobs[i]) {
			return fmt.Errorf("ceremony: the genesis key %s is not the key the ceremony made for that circuit", s.Name)
		}
	}
	return nil
}

// GenesisKeys is the `keys` object of the `stage-b` section of a genesis, from the five keys of a ceremony.
func GenesisKeys(blobs [][]byte) (map[string]string, error) {
	if len(blobs) != len(circuit.Specs) {
		return nil, fmt.Errorf("ceremony: %d keys, the chain has %d circuits", len(blobs), len(circuit.Specs))
	}
	out := map[string]string{}
	for i, s := range circuit.Specs {
		out[s.Name] = "0x" + hex.EncodeToString(blobs[i])
	}
	return out, nil
}
