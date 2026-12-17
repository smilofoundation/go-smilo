package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"
	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
	"go-smilo-stageb-circuit/wallet"
)

func fe(n uint64) string {
	return wallet.Hex(circuit.Hash(circuitElem(n)))
}

func circuitElem(n uint64) (e fr.Element) { e.SetUint64(n); return }

func keysDir(t *testing.T, names ...string) string {
	dir := t.TempDir()
	for _, name := range names {
		for _, spec := range circuit.Specs {
			if spec.Name != name {
				continue
			}
			ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, spec.New())
			require.NoError(t, err)
			pk, _, err := groth16.Setup(ccs)
			require.NoError(t, err)
			f, err := os.Create(filepath.Join(dir, name+".pk"))
			require.NoError(t, err)
			_, err = pk.WriteTo(f)
			require.NoError(t, err)
			require.NoError(t, f.Close())
		}
	}
	return dir
}

func TestCLIFlow(t *testing.T) {
	keys := keysDir(t, "deposit", "exit", "bond", "unshield")
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }

	// a chain: one judged seat (the genesis seat of the holder), a list of its term
	seat := &wallet.Seat{Nk: wallet.Hex(circuitElem(11)), Rho: wallet.Hex(circuitElem(12)), Bal: "1000000", Kh: [2]string{wallet.Hex(circuitElem(77)), ""}}
	commit, err := seat.Commit()
	require.NoError(t, err)
	chain := &wallet.Chain{Domain: wallet.Hex(circuitElem(5)), SeatSize: "1000000", SeatFloor: "800000", RelayFee: "1000", Term: 2, RegTerm: 3, JudgedCount: 1,
		Notes: []string{wallet.Hex(commit)}, Lists: [][]wallet.Record{{{KeyHash: wallet.Hex(circuitElem(77)), Reward: "5000", Rate: 0}}}}
	acc, err := chain.Check()
	require.NoError(t, err)
	chain.VerdictAcc = wallet.Hex(acc)
	save := func() {
		b, _ := json.Marshal(chain)
		require.NoError(t, os.WriteFile(p("chain.json"), b, 0o644))
	}
	save()
	notes := func(f string) *noteFile {
		var n noteFile
		require.NoError(t, readJSON(p(f), &n))
		return &n
	}
	require.NoError(t, writeJSON(p("seat0.json"), &noteFile{Seat: seat}, 0o600))
	relayer := "0x00000000000000000000000000000000000abc00"
	var out bytes.Buffer
	do := func(args ...string) error { out.Reset(); return run(args, &out) }

	// a deposit: a new seat note of a secret the tool made, and the calldata
	require.NoError(t, do("deposit", "-chain", p("chain.json"), "-keys", keys, "-origin", relayer, "-nonce", "3", "-note-out", p("dep.json"), "-out", p("dep.hex")))
	hexTx, err := os.ReadFile(p("dep.hex"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(hexTx), "0x10"), "the operation byte of a deposit")
	require.Len(t, strings.TrimSpace(string(hexTx)), 2+2*(1+32+256))
	st, err := os.Stat(p("dep.json"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "a note holds a secret")
	require.Equal(t, "1000000", notes("dep.json").Seat.Bal)
	// nothing is overwritten
	require.Error(t, do("deposit", "-chain", p("chain.json"), "-keys", keys, "-origin", relayer, "-nonce", "3", "-note-out", p("dep.json"), "-out", p("dep2.hex")))
	_, err = os.Stat(p("dep2.hex"))
	require.True(t, os.IsNotExist(err), "a refused command writes no transaction")

	// an exit of the seat of the holder, then (the value note is on the chain) a bond and an unshield
	require.NoError(t, do("exit", "-chain", p("chain.json"), "-keys", keys, "-note", p("seat0.json"), "-relayer", relayer, "-note-out", p("val.json"), "-out", p("exit.hex")))
	val := notes("val.json").Value
	require.Equal(t, "1004000", val.Value)
	c, err := val.Commit()
	require.NoError(t, err)
	chain.Notes = append(chain.Notes, wallet.Hex(c))
	save()
	require.NoError(t, do("bond", "-chain", p("chain.json"), "-keys", keys, "-note", p("val.json"), "-relayer", relayer, "-note-out", p("seat1.json"), "-change-out", p("chg.json"), "-out", p("bond.hex")))
	chg := notes("chg.json").Value
	require.Equal(t, "3000", chg.Value)
	require.Equal(t, uint64(2), notes("seat1.json").Seat.Born)
	cc, err := chg.Commit()
	require.NoError(t, err)
	chain.Notes = append(chain.Notes, wallet.Hex(cc))
	save()
	require.NoError(t, do("unshield", "-chain", p("chain.json"), "-keys", keys, "-note", p("chg.json"), "-amount", "1500", "-to", "0x00000000000000000000000000000000000000aa",
		"-relayer", relayer, "-note-out", p("rest.json"), "-out", p("un.hex")))
	require.Equal(t, "500", notes("rest.json").Value.Value)

	// refusals: a seat is not a value note, a missing flag, a bad address, an unknown command, a key which is not there
	require.Error(t, do("bond", "-chain", p("chain.json"), "-keys", keys, "-note", p("seat0.json"), "-relayer", relayer, "-note-out", p("x.json"), "-change-out", p("y.json"), "-out", p("z.hex")))
	require.Error(t, do("exit", "-chain", p("chain.json"), "-keys", keys, "-relayer", relayer, "-note-out", p("x.json"), "-out", p("z.hex")))
	require.Error(t, do("exit", "-chain", p("chain.json"), "-keys", keys, "-note", p("seat0.json"), "-relayer", "0x12", "-note-out", p("x.json"), "-out", p("z.hex")))
	require.Error(t, do("nothing"))
	require.Error(t, do("exit", "-chain", p("chain.json"), "-keys", t.TempDir(), "-note", p("seat0.json"), "-relayer", relayer, "-note-out", p("x.json"), "-out", p("z.hex")))
	require.Error(t, do())
	// an exit of a note the chain does not have
	require.NoError(t, writeJSON(p("other.json"), &noteFile{Seat: &wallet.Seat{Nk: fe(1), Rho: fe(2), Bal: "1"}}, 0o600))
	require.Error(t, do("exit", "-chain", p("chain.json"), "-keys", keys, "-note", p("other.json"), "-relayer", relayer, "-note-out", p("x.json"), "-out", p("z.hex")))
}

// A genesis seat: the key of the term 0 in the first slot, the seat size, the commitment a genesis note carries.
func TestCLIGenesisSeat(t *testing.T) {
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }
	require.NoError(t, os.WriteFile(p("key.json"), []byte(`{"keyHash":"`+fe(4)+`"}`), 0o600))
	var out bytes.Buffer
	require.NoError(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-key", p("key.json"), "-note-out", p("seat.json"), "-out", p("commit.txt")}, &out))
	var n noteFile
	require.NoError(t, readJSON(p("seat.json"), &n))
	require.Equal(t, [2]string{fe(4), ""}, n.Seat.Kh)
	require.Equal(t, [2]uint64{0, 0}, n.Seat.T)
	require.Equal(t, uint64(0), n.Seat.Born)
	c, err := n.Seat.Commit()
	require.NoError(t, err)
	got, err := os.ReadFile(p("commit.txt"))
	require.NoError(t, err)
	require.Equal(t, wallet.Hex(c)+"\n", string(got))
	st, err := os.Stat(p("seat.json"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	// two seats of the same key are two notes
	require.NoError(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-key", p("key.json"), "-note-out", p("seat2.json"), "-out", p("commit2.txt")}, &out))
	got2, _ := os.ReadFile(p("commit2.txt"))
	require.NotEqual(t, got, got2)
	// refusals: a seat size which is not a number, a key file without a hash
	require.Error(t, run([]string{"genesis-seat", "-seat-size", "x", "-key", p("key.json"), "-note-out", p("a.json"), "-out", p("a.txt")}, &out))
	require.NoError(t, os.WriteFile(p("nokey.json"), []byte(`{}`), 0o600))
	require.Error(t, run([]string{"genesis-seat", "-seat-size", "1", "-key", p("nokey.json"), "-note-out", p("b.json"), "-out", p("b.txt")}, &out))
	require.Error(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-key", p("key.json"), "-note-out", p("seat.json"), "-out", p("c.txt")}, &out), "a note is never overwritten")
}

// A seat with no key: both slots empty, the commitment of the genesis entry; -key and -no-key are one or the other.
func TestCLIGenesisSeatWithNoKey(t *testing.T) {
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }
	require.NoError(t, os.WriteFile(p("key.json"), []byte(`{"keyHash":"`+fe(4)+`"}`), 0o600))
	var out bytes.Buffer
	require.NoError(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-no-key", "-note-out", p("seat.json"), "-out", p("commit.txt")}, &out))
	var n noteFile
	require.NoError(t, readJSON(p("seat.json"), &n))
	require.Equal(t, [2]string{"", ""}, n.Seat.Kh)
	c, err := n.Seat.Commit()
	require.NoError(t, err)
	got, err := os.ReadFile(p("commit.txt"))
	require.NoError(t, err)
	require.Equal(t, wallet.Hex(c)+"\n", string(got))
	// the same note with a key is another commitment
	require.NoError(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-key", p("key.json"), "-note-out", p("keyed.json"), "-out", p("commit2.txt")}, &out))
	require.Error(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-key", p("key.json"), "-no-key", "-note-out", p("x.json"), "-out", p("x.txt")}, &out), "both")
	require.Error(t, run([]string{"genesis-seat", "-seat-size", "1000000", "-note-out", p("y.json"), "-out", p("y.txt")}, &out), "neither")
}
