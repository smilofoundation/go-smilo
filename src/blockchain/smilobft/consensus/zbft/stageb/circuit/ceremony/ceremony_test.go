package ceremony

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	bn254 "github.com/consensys/gnark-crypto/ecc/bn254"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn "github.com/consensys/gnark/backend/groth16/bn254"
	mpc "github.com/consensys/gnark/backend/groth16/bn254/mpcsetup"
	"github.com/consensys/gnark/frontend"
	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// The tests run a real ceremony on the deposit circuit (1,789 constraints) at the smallest domain, 2^11: the same code as the chain's, with
// the size the tool allows least. The full size is run by `ZBFT_CEREMONY_FULL=1 go test -run TestFullCeremony` (see the runbook).

const testN = 1 << 11

var (
	beacon1 = bytes.Repeat([]byte{0x11}, 32)
	beacon2 = bytes.Repeat([]byte{0x22}, 32)
)

type run struct {
	dir     string
	p1      []string
	commons *mpc.SrsCommons
	c       *Compiled
	p2      []string
	start   *mpc.Phase2
	keys    *Keys
}

// phase1 makes the chain of `parties` contributions and seals it.
func phase1(t *testing.T, dir string, parties int, n uint64) ([]string, *mpc.SrsCommons) {
	t.Helper()
	p, err := NewPhase1(n)
	require.NoError(t, err)
	var files []string
	prev := filepath.Join(dir, "p1-000.bin")
	require.NoError(t, WritePhase1(prev, p))
	for i := 1; i <= parties; i++ {
		next := filepath.Join(dir, "p1-"+string(rune('0'+i/100%10))+string(rune('0'+i/10%10))+string(rune('0'+i%10))+".bin")
		_, _, err := ContributePhase1(prev, next, "", n)
		require.NoError(t, err)
		files = append(files, next)
		prev = next
	}
	commons, err := SealPhase1(files, n, beacon1)
	require.NoError(t, err)
	return files, &commons
}

var sharedDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ceremony-test")
	if err != nil {
		panic(err)
	}
	sharedDir = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func mini(t *testing.T) *run {
	t.Helper()
	dir := sharedDir // the run is shared by the tests: it outlives the test which makes it
	r := &run{dir: dir}
	r.p1, r.commons = phase1(t, dir, 3, testN)
	var err error
	r.c, err = Compile("deposit")
	require.NoError(t, err)
	start, _, err := StartPhase2(r.c, r.commons)
	require.NoError(t, err)
	r.start = start
	prev := filepath.Join(dir, "p2-000.bin")
	require.NoError(t, writeTo(prev, start))
	for i := 1; i <= 3; i++ {
		next := filepath.Join(dir, "p2-00"+string(rune('0'+i))+".bin")
		_, _, err := ContributePhase2(prev, next, "", r.start)
		require.NoError(t, err)
		r.p2 = append(r.p2, next)
		prev = next
	}
	r.keys, err = SealPhase2(r.c, r.commons, r.p2, beacon1, beacon2)
	require.NoError(t, err)
	return r
}

// proves makes the honest witness of the circuit and verifies it under vk.
func proves(t *testing.T, r *run, pk groth16.ProvingKey, vk groth16.VerifyingKey) error {
	t.Helper()
	full, err := frontend.NewWitness(r.c.Spec.Default(), ecc.BN254.ScalarField())
	require.NoError(t, err)
	pub, err := full.Public()
	require.NoError(t, err)
	proof, err := groth16.Prove(r.c.R1CS, pk, full)
	require.NoError(t, err)
	return groth16.Verify(proof, vk, pub)
}

var shared *run

func sharedRun(t *testing.T) *run {
	t.Helper()
	if shared == nil {
		shared = mini(t)
	}
	return shared
}

func TestMiniCeremonyMakesKeysWhichProve(t *testing.T) {
	r := sharedRun(t)
	require.NoError(t, proves(t, r, r.keys.PK, r.keys.VK), "a proof made under the keys of the ceremony verifies under its verifying key")

	// a proof under the keys of the ceremony is not a proof under the single party keys of the fixtures, and the reverse
	cs := r.c.R1CS
	pk0, vk0, err := groth16.Setup(cs)
	require.NoError(t, err)
	require.NoError(t, proves(t, r, pk0, vk0))
	require.Error(t, proves(t, r, r.keys.PK, vk0))
	require.Error(t, proves(t, r, pk0, r.keys.VK))

	// the keys of the node: alpha, beta, gamma, delta, then the points of the inputs, as the fixtures write them
	blob, err := NodeVK(r.keys.VK)
	require.NoError(t, err)
	v := r.keys.VK.(*groth16bn.VerifyingKey)
	require.Len(t, blob, 64+3*128+len(v.G1.K)*64)
	a := v.G1.Alpha.RawBytes()
	require.Equal(t, a[:], blob[:64])
	d := v.G2.Delta.RawBytes()
	require.Equal(t, d[:], blob[64+2*128:64+3*128])
	k0 := v.G1.K[0].RawBytes()
	require.Equal(t, k0[:], blob[64+3*128:64+3*128+64])
}

func TestTheSealIsReproducible(t *testing.T) {
	r := sharedRun(t)
	again, err := SealPhase2(r.c, r.commons, r.p2, beacon1, beacon2)
	require.NoError(t, err)
	a, err := NodeVK(r.keys.VK)
	require.NoError(t, err)
	b, err := NodeVK(again.VK)
	require.NoError(t, err)
	require.Equal(t, a, b, "anyone who runs the seal again from the transcripts gets the same key")
	// and a seal with another beacon is another key
	other, err := SealPhase2(r.c, r.commons, r.p2, beacon1, bytes.Repeat([]byte{0x33}, 32))
	require.NoError(t, err)
	c, err := NodeVK(other.VK)
	require.NoError(t, err)
	require.NotEqual(t, a, c)
}

func TestExportedFixtureCarriesTheKeysOfTheCeremony(t *testing.T) {
	r := sharedRun(t)
	dir := t.TempDir()
	t.Chdir("..") // the pin of the fixture reads the sources of the circuit from the working directory
	_, _, err := circuit.ExportFixtureWithKeys(dir, r.c.Spec, r.c.R1CS, r.keys.PK, r.keys.VK)
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, "deposit.json"))
	require.NoError(t, err)
	var f struct {
		Alpha, Beta, Gamma, Delta string
		K                         []string
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	blob, err := NodeVK(r.keys.VK)
	require.NoError(t, err)
	want := f.Alpha + f.Beta + f.Gamma + f.Delta + strings.Join(f.K, "")
	require.Equal(t, want, hex.EncodeToString(blob), "the blob of the node is what the fixture holds")
}

func TestBeacons(t *testing.T) {
	for name, s := range map[string]string{"empty": "", "short": "0x1234", "31 bytes": strings.Repeat("ab", 31), "not hex": strings.Repeat("zz", 32)} {
		_, err := ParseBeacon(s)
		require.Error(t, err, name)
	}
	b, err := ParseBeacon("0x" + strings.Repeat("ab", 32))
	require.NoError(t, err)
	require.Len(t, b, 32)
	_, err = ParseBeacon(strings.Repeat("ab", 64))
	require.NoError(t, err)

	r := sharedRun(t)
	_, err = SealPhase2(r.c, r.commons, r.p2, beacon1, beacon1)
	require.True(t, errors.Is(err, ErrSameBeacon), "%v", err)
	_, err = SealPhase2(r.c, r.commons, r.p2, beacon1, nil)
	require.True(t, errors.Is(err, ErrBeacon), "%v", err)
	_, err = SealPhase2(r.c, r.commons, r.p2, beacon1, make([]byte, 31))
	require.True(t, errors.Is(err, ErrBeacon), "%v", err)
	_, err = SealPhase1(r.p1, testN, nil)
	require.True(t, errors.Is(err, ErrBeacon), "%v", err)
	_, err = SealPhase1(r.p1, testN, make([]byte, 31))
	require.True(t, errors.Is(err, ErrBeacon), "%v", err)
}

func TestPhase1ChainMustBeIntact(t *testing.T) {
	r := sharedRun(t)
	// a step left out: the third file does not follow the first
	_, err := SealPhase1([]string{r.p1[0], r.p1[2]}, testN, beacon1)
	require.Error(t, err, "a skipped step")
	// the same file twice
	_, err = SealPhase1([]string{r.p1[0], r.p1[0]}, testN, beacon1)
	require.Error(t, err, "a repeated contribution")
	// out of order
	_, err = SealPhase1([]string{r.p1[1], r.p1[0], r.p1[2]}, testN, beacon1)
	require.Error(t, err, "files in another order")
	// no contribution at all
	_, err = SealPhase1(nil, testN, beacon1)
	require.Error(t, err)
	// the whole chain, which is fine
	_, err = SealPhase1(r.p1, testN, beacon1)
	require.NoError(t, err)

	// a byte changed inside a file: in the powers of tau (the proofs of the step no longer hold)
	raw, err := os.ReadFile(r.p1[1])
	require.NoError(t, err)
	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)/2] ^= 0x01
	bad := filepath.Join(t.TempDir(), "flipped.bin")
	require.NoError(t, os.WriteFile(bad, flipped, 0o644))
	_, err = SealPhase1([]string{r.p1[0], bad, r.p1[2]}, testN, beacon1)
	require.Error(t, err, "a changed byte")
}

func TestHostileFilesAreRefusedBeforeTheyAllocate(t *testing.T) {
	r := sharedRun(t)
	raw, err := os.ReadFile(r.p1[0])
	require.NoError(t, err)

	// the size is not a contribution of this ceremony: truncated, extended, empty
	for name, b := range map[string][]byte{"truncated": raw[:len(raw)-1], "extended": append(append([]byte(nil), raw...), 0), "empty": nil, "half": raw[:len(raw)/2]} {
		_, err := DecodePhase1(b, testN)
		require.True(t, errors.Is(err, ErrFileSize), "%s: %v", name, err)
	}
	// the number N inside the file is not the ceremony's (a file which claims a huge domain would make the library allocate for it)
	size, off, err := phase1Size(testN)
	require.NoError(t, err)
	require.Equal(t, size, int64(len(raw)))
	forged := append([]byte(nil), raw...)
	forged[off+3] = 0xff // N = 2^11 | 0xff << 32
	_, err = DecodePhase1(forged, testN)
	require.True(t, errors.Is(err, ErrFileN), "%v", err)
	forged = append([]byte(nil), raw...)
	forged[off+7] ^= 1
	_, err = DecodePhase1(forged, testN)
	require.True(t, errors.Is(err, ErrFileN), "%v", err)
	// a file of another domain size
	other, err := NewPhase1(1 << 12)
	require.NoError(t, err)
	var buf bytes.Buffer
	_, err = other.WriteTo(&buf)
	require.NoError(t, err)
	_, err = DecodePhase1(buf.Bytes(), testN)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	_, err = DecodePhase1(raw, 1<<12)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	// domain sizes the tool does not run
	for _, n := range []uint64{0, 1, 1 << 10, 3000, 1 << 21} {
		_, err := NewPhase1(n)
		require.Error(t, err, "%d", n)
	}

	// the commons file: the same checks
	path := filepath.Join(t.TempDir(), "commons.bin")
	require.NoError(t, WriteCommons(path, r.commons))
	c, err := ReadCommons(path, testN)
	require.NoError(t, err)
	require.Equal(t, r.commons.G1.Tau[1], c.G1.Tau[1])
	_, err = ReadCommons(path, 1<<12)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	craw, err := os.ReadFile(path)
	require.NoError(t, err)
	craw[7] ^= 1
	require.NoError(t, os.WriteFile(path, craw, 0o644))
	_, err = ReadCommons(path, testN)
	require.True(t, errors.Is(err, ErrFileN), "%v", err)
}

func TestPhase2ChainMustBeIntact(t *testing.T) {
	r := sharedRun(t)
	_, err := SealPhase2(r.c, r.commons, []string{r.p2[0], r.p2[2]}, beacon1, beacon2)
	require.Error(t, err, "a skipped step")
	_, err = SealPhase2(r.c, r.commons, []string{r.p2[1], r.p2[0], r.p2[2]}, beacon1, beacon2)
	require.Error(t, err, "files in another order")
	_, err = SealPhase2(r.c, r.commons, nil, beacon1, beacon2)
	require.Error(t, err, "no contribution")

	raw, err := os.ReadFile(r.p2[1])
	require.NoError(t, err)
	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)/2] ^= 0x01
	bad := filepath.Join(t.TempDir(), "flipped.bin")
	require.NoError(t, os.WriteFile(bad, flipped, 0o644))
	_, err = SealPhase2(r.c, r.commons, []string{r.p2[0], bad, r.p2[2]}, beacon1, beacon2)
	require.Error(t, err, "a changed byte")
}

// The circuit is compiled again by the tool: a chain made for one circuit does not seal as another, and the chain of another ceremony's
// powers of tau does not verify under these commons.
func TestAChainDoesNotSealForAnotherCircuitOrAnotherPhase1(t *testing.T) {
	r := sharedRun(t)
	exit, err := Compile("exit") // 24,195 constraints: it does not even fit the domain
	require.NoError(t, err)
	_, err = SealPhase2(exit, r.commons, r.p2, beacon1, beacon2)
	require.Error(t, err)

	otherFiles, otherCommons := phase1(t, t.TempDir(), 1, testN)
	_ = otherFiles
	_, err = SealPhase2(r.c, otherCommons, r.p2, beacon1, beacon2)
	require.Error(t, err, "phase 2 files made over other powers of tau")

	_, err = Compile("nothing")
	require.Error(t, err)
}

func TestCheckVKRefusesCommitments(t *testing.T) {
	r := sharedRun(t)
	v := r.keys.VK.(*groth16bn.VerifyingKey)
	cp := *v
	cp.PublicAndCommitmentCommitted = [][]int{{1}}
	_, err := NodeVK(&cp)
	require.True(t, errors.Is(err, ErrCommitment), "%v", err)
}

func TestCompilationIsTheSameInAnotherProcess(t *testing.T) {
	c, err := Compile("deposit")
	require.NoError(t, err)
	if os.Getenv("CEREMONY_CHILD") != "" {
		os.WriteFile(os.Getenv("CEREMONY_CHILD"), []byte(c.Sha256), 0o644)
		return
	}
	out := filepath.Join(t.TempDir(), "hash")
	cmd := exec.Command(os.Args[0], "-test.run", "^TestCompilationIsTheSameInAnotherProcess$")
	cmd.Env = append(os.Environ(), "CEREMONY_CHILD="+out)
	require.NoError(t, cmd.Run())
	child, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Equal(t, c.Sha256, string(child), "the hash of the constraint system does not depend on the process")
	other, err := Compile("register")
	require.NoError(t, err)
	require.NotEqual(t, c.Sha256, other.Sha256)
}

func TestFilesOfTheTranscriptAreNeverOverwritten(t *testing.T) {
	r := sharedRun(t)
	_, _, err := ContributePhase1(r.p1[0], r.p1[1], "", testN) // the output exists
	require.Error(t, err)
	_, _, err = ContributePhase2(r.p2[0], r.p2[1], "", r.start)
	require.Error(t, err)
}

// A contributor who is given the file before the one it contributes to checks the step first: a bad step stops it.
func TestContributorChecksTheStepBefore(t *testing.T) {
	r := sharedRun(t)
	dir := t.TempDir()
	_, _, err := ContributePhase1(r.p1[1], filepath.Join(dir, "ok.bin"), r.p1[0], testN)
	require.NoError(t, err, "a good step")
	_, _, err = ContributePhase1(r.p1[2], filepath.Join(dir, "bad.bin"), r.p1[0], testN)
	require.Error(t, err, "the file before is not the one this follows")
	_, err = os.Stat(filepath.Join(dir, "bad.bin"))
	require.True(t, os.IsNotExist(err), "nothing is written for a refused step")
}

// A phase 2 contributor who is given the file before the one it contributes to checks the step first.
func TestPhase2ContributorChecksTheStepBefore(t *testing.T) {
	r := sharedRun(t)
	dir := t.TempDir()
	_, _, err := ContributePhase2(r.p2[1], filepath.Join(dir, "ok.bin"), r.p2[0], r.start)
	require.NoError(t, err, "a good step")
	_, _, err = ContributePhase2(r.p2[2], filepath.Join(dir, "bad.bin"), r.p2[0], r.start)
	require.Error(t, err, "the file before is not the one this follows")
	_, err = os.Stat(filepath.Join(dir, "bad.bin"))
	require.True(t, os.IsNotExist(err), "nothing is written for a refused step")
}

func TestPhase2FilesOfAnotherCircuitAreRefused(t *testing.T) {
	r := sharedRun(t)
	// the start of another circuit (another size) refuses these files before they are read
	other := *r.start
	other.Parameters.G1.PKK = append(append(other.Parameters.G1.PKK[:0:0], r.start.Parameters.G1.PKK...), bn254.G1Affine{}) // one secret input more
	otherStart := &other
	_, err := ReadPhase2(r.p2[0], otherStart)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	_, err = ReadPhase2(r.p2[0], r.start)
	require.NoError(t, err)
}

// A file of the right size which states a list of four billion points would make the library allocate a terabyte before it reads one
// point (a fatal out of memory, which no recover catches): the lengths are checked against the circuit's before the library reads.
func TestPhase2ListLengthsAreCheckedBeforeTheyAllocate(t *testing.T) {
	r := sharedRun(t)
	raw, err := os.ReadFile(r.p2[0])
	require.NoError(t, err)
	g := &r.start.Parameters
	pkkAt := 2 + g1Size
	zAt := pkkAt + 4 + len(g.G1.PKK)*g1Size
	for name, at := range map[string]int{"the commitments": 0, "PKK": pkkAt, "Z": zAt} {
		forged := append([]byte{}, raw...)
		forged[at] ^= 0xff
		if at != 0 {
			forged[at] = 0xff
			forged[at+1] = 0xff
			forged[at+2] = 0xff
			forged[at+3] = 0xf0
		}
		path := filepath.Join(t.TempDir(), "forged.bin")
		require.NoError(t, os.WriteFile(path, forged, 0o644))
		_, err := ReadPhase2(path, r.start)
		require.True(t, errors.Is(err, ErrFileSize), "%s: %v", name, err)
	}
	// a file of a size which is not one of the circuit's, and a directory, are refused without being read
	_, err = ReadPhase2(t.TempDir(), r.start)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	_, err = ReadPhase1(t.TempDir(), testN)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
	big := filepath.Join(t.TempDir(), "big.bin")
	f, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(50<<30)) // a sparse file of 50 GiB
	require.NoError(t, f.Close())
	_, err = ReadPhase1(big, testN)
	require.True(t, errors.Is(err, ErrFileSize), "%v", err)
}

func TestFullCeremony(t *testing.T) {
	if os.Getenv("ZBFT_CEREMONY_FULL") == "" {
		t.Skip("set ZBFT_CEREMONY_FULL=1: five circuits at the domain of the chain, minutes")
	}
	dir := t.TempDir()
	_, commons := phase1(t, dir, 2, DomainSize)
	for _, s := range circuit.Specs {
		c, err := Compile(s.Name)
		require.NoError(t, err)
		start, _, err := StartPhase2(c, commons)
		require.NoError(t, err)
		first := filepath.Join(dir, s.Name+"-000.bin")
		require.NoError(t, writeTo(first, start))
		var files []string
		prev := first
		for i := 1; i <= 2; i++ {
			next := filepath.Join(dir, s.Name+"-00"+string(rune('0'+i))+".bin")
			_, _, err := ContributePhase2(prev, next, "", start)
			require.NoError(t, err)
			files = append(files, next)
			prev = next
		}
		keys, err := SealPhase2(c, commons, files, beacon1, beacon2)
		require.NoError(t, err)
		blob, err := NodeVK(keys.VK)
		require.NoError(t, err)
		t.Logf("%s: %d constraints, node key %d bytes", s.Name, c.R1CS.GetNbConstraints(), len(blob))
		full, err := frontend.NewWitness(s.Default(), ecc.BN254.ScalarField())
		require.NoError(t, err)
		pub, err := full.Public()
		require.NoError(t, err)
		proof, err := groth16.Prove(c.R1CS, keys.PK, full)
		require.NoError(t, err)
		require.NoError(t, groth16.Verify(proof, keys.VK, pub), s.Name)
	}
}

// TestWriteMiniVector writes the fixture of the mini ceremony (the deposit circuit, three parties at 2^11) to the directory of the
// environment variable ZBFT_CEREMONY_MINI_VECTOR: the node's test (stageb, TestCeremonySealedKeyVerifiesInTheNodeVerifier) reads
// testdata/ceremony_mini_deposit.json to show that a key of this tool, in the blob the genesis holds, verifies a proof in the node's own
// verifier. A new file has another key and proof (the contributors' randomness): it checks the same.
//
//	ZBFT_CEREMONY_MINI_VECTOR=../../testdata go test -run TestWriteMiniVector .
func TestWriteMiniVector(t *testing.T) {
	dir := os.Getenv("ZBFT_CEREMONY_MINI_VECTOR")
	if dir == "" {
		t.Skip("ZBFT_CEREMONY_MINI_VECTOR is not set")
	}
	abs, err := filepath.Abs(dir)
	require.NoError(t, err)
	r := sharedRun(t)
	t.Chdir("..")
	tmp := t.TempDir()
	_, _, err = circuit.ExportFixtureWithKeys(tmp, r.c.Spec, r.c.R1CS, r.keys.PK, r.keys.VK)
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(tmp, "deposit.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(abs, "ceremony_mini_deposit.json"), raw, 0o644))
}
