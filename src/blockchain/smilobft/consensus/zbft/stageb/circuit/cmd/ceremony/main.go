// ceremony runs the multi party setup of the Groth16 keys of ZBFT stage B (docs/runbooks/zbft-stageb-ceremony.md).
//
//	ceremony phase1-init        -out FILE [-n 32768]
//	ceremony phase1-contribute  -in FILE -out FILE [-prev FILE] [-n 32768]
//	ceremony phase1-seal        -files A,B,C -beacon HEX -dir DIR [-n 32768]
//	ceremony phase2-init        -circuit NAME -commons FILE -out FILE [-n 32768]
//	ceremony phase2-contribute  -circuit NAME -commons FILE -in FILE -out FILE [-prev FILE] [-n 32768]
//	ceremony phase2-finish      -circuit NAME -commons FILE -phase1 FILE -files A,B,C -beacon HEX -dir DIR
//	ceremony manifest           -dir DIR -out FILE
//	ceremony check              -manifest FILE -dir DIR [-genesis FILE] [-allow-small] [-min-parties N] [-expect-hash H1,H2]
//	ceremony genesis-keys       -manifest FILE -dir DIR [-allow-small]
//
// It runs in the directory of the circuits (the module): the keys carry the hash of their sources. Every command prints the SHA-256 of
// the files it reads and writes; a party publishes the hash of what it contributed.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	circuit "go-smilo-stageb-circuit"
	"go-smilo-stageb-circuit/ceremony"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ceremony:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage: ceremony phase1-init|phase1-contribute|phase1-seal|phase2-init|phase2-contribute|phase2-finish|manifest|check|genesis-keys [flags] (see the top of main.go)")

func run(argv []string, w io.Writer) error {
	if len(argv) < 1 {
		return errUsage
	}
	cmd, args := argv[0], argv[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		in       = fs.String("in", "", "the file to read")
		out      = fs.String("out", "", "the file to write")
		prev     = fs.String("prev", "", "the file before -in, to verify the last step first")
		files    = fs.String("files", "", "the contributions, in order, separated by commas")
		beacon   = fs.String("beacon", "", "the beacon, hex, at least 32 bytes")
		dir      = fs.String("dir", ".", "the directory of the transcript")
		name     = fs.String("circuit", "", "register, deposit, exit, bond or unshield")
		commons  = fs.String("commons", "", "the sealed phase 1 (the output of phase1-seal)")
		phase1   = fs.String("phase1", "phase1.json", "the record of phase 1 (the output of phase1-seal)")
		manifest = fs.String("manifest", "manifest.json", "the manifest of the ceremony")
		genesis  = fs.String("genesis", "", "a genesis to compare the keys with")
		minParty = fs.Int("min-parties", 2, "check: the least number of contributions in phase 1 and in each phase 2")
		expect   = fs.String("expect-hash", "", "check: hashes of files which parties published, separated by commas; each must be in the transcript")
		small    = fs.Bool("allow-small", false, "accept a domain size below the chain's (a test ceremony)")
		n        = fs.Uint64("n", ceremony.DomainSize, "the domain size")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	list := func() []string {
		if *files == "" {
			return nil
		}
		return strings.Split(*files, ",")
	}
	show := func(path string) error {
		h, err := ceremony.SHA256(path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s %s\n", h, path)
		return err
	}
	switch cmd {
	case "phase1-init":
		p, err := ceremony.NewPhase1(*n)
		if err != nil {
			return err
		}
		if err := ceremony.WritePhase1(*out, p); err != nil {
			return err
		}
		return show(*out)
	case "phase1-contribute":
		a, b, err := ceremony.ContributePhase1(*in, *out, *prev, *n)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "in  %s\nout %s\n", a, b)
		return err
	case "phase1-seal":
		b, err := ceremony.ParseBeacon(*beacon)
		if err != nil {
			return err
		}
		rec, err := ceremony.SealPhase1Into(*dir, list(), *n, b)
		if err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(*dir, "phase1.json"), rec); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "commons %s\n", rec.Commons.SHA256)
		return err
	case "phase2-init", "phase2-contribute":
		c, err := ceremony.Compile(*name)
		if err != nil {
			return err
		}
		cm, err := ceremony.ReadCommons(*commons, *n)
		if err != nil {
			return err
		}
		start, _, err := ceremony.StartPhase2(c, cm)
		if err != nil {
			return err
		}
		if cmd == "phase2-init" {
			if err := ceremony.WritePhase2(*out, start); err != nil {
				return err
			}
			return show(*out)
		}
		a, b, err := ceremony.ContributePhase2(*in, *out, *prev, start)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "in  %s\nout %s\n", a, b)
		return err
	case "phase2-finish":
		b, err := ceremony.ParseBeacon(*beacon)
		if err != nil {
			return err
		}
		var rec ceremony.Phase1Record
		if err := readJSON(*phase1, &rec); err != nil {
			return err
		}
		c, err := ceremony.Finish(*dir, ".", *name, *commons, &rec, list(), b)
		if err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(*dir, *name+".json"), c); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s: %d constraints, key %s\n", c.Name, c.Constraints, c.NodeVKHash)
		return err
	case "manifest":
		var rec ceremony.Phase1Record
		if err := readJSON(filepath.Join(*dir, "phase1.json"), &rec); err != nil {
			return err
		}
		var cs []ceremony.CircuitRecord
		for _, s := range circuit.Specs {
			var c ceremony.CircuitRecord
			if err := readJSON(filepath.Join(*dir, s.Name+".json"), &c); err != nil {
				return err
			}
			cs = append(cs, c)
		}
		m, err := ceremony.NewManifest(&rec, cs)
		if err != nil {
			return err
		}
		return ceremony.WriteManifest(*out, m)
	case "check", "genesis-keys":
		m, err := ceremony.ReadManifest(*manifest)
		if err != nil {
			return err
		}
		blobs, err := ceremony.Check(m, *dir, ceremony.CheckOptions{AllowSmall: *small, SourceDir: ".", MinParties: *minParty, Expect: splitList(*expect)})
		if err != nil {
			return err
		}
		if cmd == "genesis-keys" {
			k, err := ceremony.GenesisKeys(blobs)
			if err != nil {
				return err
			}
			raw, err := json.MarshalIndent(k, "", "  ")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(w, string(raw))
			return err
		}
		if *genesis != "" {
			raw, err := os.ReadFile(*genesis)
			if err != nil {
				return err
			}
			if err := ceremony.CheckGenesis(raw, blobs); err != nil {
				return err
			}
			fmt.Fprintln(w, "the five keys of the genesis are the keys of the ceremony")
		}
		fmt.Fprintf(w, "contributions: %d in phase 1", len(m.Phase1.Files))
		for _, c := range m.Circuits {
			fmt.Fprintf(w, ", %d in phase 2 of %s", len(c.Files), c.Name)
		}
		fmt.Fprintln(w)
		_, err = fmt.Fprintln(w, "the ceremony verifies: the whole transcript was checked from the start and the keys are the manifest's")
		return err
	}
	return errUsage
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func writeJSON(path string, v interface{}) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return ceremony.WriteFileNew(path, append(raw, '\n'))
}

func readJSON(path string, v interface{}) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
