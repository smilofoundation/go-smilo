package ceremony

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/consensys/gnark/backend/groth16"

	circuit "go-smilo-stageb-circuit"
)

// WriteDevKeys makes the keys of the five circuits for a TEST chain, from one party: `groth16.Setup` draws the secret of the setup in
// this process, which therefore knows how to forge a proof. Never for a chain which holds value or which anyone else can reach; a chain
// takes the keys of a ceremony (`ceremony check` refuses these: they have no transcript). It writes <circuit>.pk, <circuit>.vk (gnark's own format) and <circuit>.nodevk into
// dir, in the files and formats of `Finish`, and genesis-keys.json (the `keys` object of the stage-b section of a genesis). Files are
// written new: it never writes over a file (a run which fails half way leaves its files: use a new directory) and TEST-KEYS-ONE-PARTY.txt says in
// the directory what the keys are.
func WriteDevKeys(dir string) error {
	blobs := make([][]byte, 0, len(circuit.Specs))
	for _, s := range circuit.Specs {
		c, err := Compile(s.Name)
		if err != nil {
			return err
		}
		pk, vk, err := groth16.Setup(c.R1CS)
		if err != nil {
			return fmt.Errorf("devkeys: %s: %w", s.Name, err)
		}
		blob, err := NodeVK(vk)
		if err != nil {
			return err
		}
		if err := writeTo(filepath.Join(dir, s.Name+".pk"), pk); err != nil {
			return err
		}
		if err := writeTo(filepath.Join(dir, s.Name+".vk"), vk); err != nil {
			return err
		}
		if err := WriteFileNew(filepath.Join(dir, s.Name+".nodevk"), []byte(hex.EncodeToString(blob)+"\n")); err != nil {
			return err
		}
		blobs = append(blobs, blob)
	}
	if err := WriteFileNew(filepath.Join(dir, "TEST-KEYS-ONE-PARTY.txt"), []byte("These keys were made by ONE party (devkeys): the secret of the setup was in that process, so whoever ran it can forge a proof.\nThey are for a test chain only. A chain which holds value takes the keys of a ceremony (ceremony check refuses these files: they have no transcript).\n")); err != nil {
		return err
	}
	keys, err := GenesisKeys(blobs)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileNew(filepath.Join(dir, "genesis-keys.json"), append(raw, '\n'))
}
