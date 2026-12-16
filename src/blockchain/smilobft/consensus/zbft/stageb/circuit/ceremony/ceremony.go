// Package ceremony is the multi party setup of the Groth16 keys of stage B (docs/runbooks/zbft-stageb-ceremony.md).
//
// A single party setup (groth16.Setup, what the test fixtures use) leaves one party who knows the toxic waste and can forge any proof,
// that is mint notes and keys. Here the keys come from the MPC of gnark (powers of tau, then one phase 2 for each circuit) and are safe
// when at least one contributor kept its secret from everyone and then destroyed it.
//
// The tool trusts no file it is given: the start of each chain is made again by the tool (the empty phase 1 of the size N, the phase 2
// of the circuit compiled from the pinned sources here), the chain is verified step by step, and the beacons which close the two phases
// are checked for their length and for being different. Contributors enter no entropy of their own: the library draws it from
// crypto/rand (a contributor who wants more mixes it into the operating system, on an offline machine).
package ceremony

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn "github.com/consensys/gnark/backend/groth16/bn254"
	mpc "github.com/consensys/gnark/backend/groth16/bn254/mpcsetup"
	cs "github.com/consensys/gnark/constraint/bn254"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"

	circuit "go-smilo-stageb-circuit"
)

// DomainSize is the size N of the ceremony of a chain: a power of two at least the constraints of the largest circuit (register, 25,532).
// A key made with a smaller N cannot prove the circuit, and one made with a larger N works but costs the prover more and is not the
// one the chain's documents name: the manifest records N and `check` refuses any other.
const DomainSize = 1 << 15

// MinBeacon is the least length of a beacon, in bytes.
const MinBeacon = 32

var (
	ErrBeacon     = errors.New("ceremony: a beacon is at least 32 bytes")
	ErrSameBeacon = errors.New("ceremony: the beacons of the two phases must differ")
	ErrFileSize   = errors.New("ceremony: the file does not have the size of a contribution of this ceremony")
	ErrFileN      = errors.New("ceremony: the file is of another domain size")
	ErrCommitment = errors.New("ceremony: a circuit with commitments is not supported: the node key has no place for them")
)

// ParseBeacon reads a beacon from hex and refuses a short one (the library takes any bytes, an empty beacon included).
func ParseBeacon(s string) ([]byte, error) {
	b, err := hex.DecodeString(trim0x(s))
	if err != nil {
		return nil, fmt.Errorf("ceremony: the beacon is not hex: %w", err)
	}
	if len(b) < MinBeacon {
		return nil, ErrBeacon
	}
	return b, nil
}

func trim0x(s string) string {
	if len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		return s[2:]
	}
	return s
}

// SHA256 is the hash of a file, as hex: what the parties publish for what they contributed.
func SHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// challengeLen is the length of the challenge a contribution file carries: the SHA-256 of the file before it, with its length byte.
const challengeLen = 1 + sha256.Size

// ---------------------------------------------------------------------------------------------------------------------------------
// Phase 1

func checkN(n uint64) error {
	if n < 1<<11 || n > 1<<20 || n&(n-1) != 0 {
		return fmt.Errorf("ceremony: the domain size %d is not a power of two between 2^11 and 2^20", n)
	}
	return nil
}

// phase1Size is the size of a contribution file of phase 1 of the domain size n, and the offset of the number N in it: the encoded N
// of the commons, which the library reads and then allocates for. The tool reads that number first (ReadPhase1), so a file which says
// another N is refused before anything is allocated.
func phase1Size(n uint64) (size int64, nOffset int64, err error) {
	if err := checkN(n); err != nil {
		return 0, 0, err
	}
	commons, err := mpc.VerifyPhase1(n, make([]byte, MinBeacon)) // no contribution: the commons of the empty phase 1
	if err != nil {
		return 0, 0, err
	}
	var c counter
	if _, err := commons.WriteTo(&c); err != nil {
		return 0, 0, err
	}
	var whole counter
	if _, err := mpc.NewPhase1(n).WriteTo(&whole); err != nil { // the empty phase 1 has a challenge of no bytes: one length byte
		return 0, 0, err
	}
	size = whole.n - 1 + challengeLen
	return size, size - challengeLen - c.n, nil
}

// NewPhase1 is the start of the chain: the empty phase 1.
func NewPhase1(n uint64) (*mpc.Phase1, error) {
	if err := checkN(n); err != nil {
		return nil, err
	}
	return mpc.NewPhase1(n), nil
}

// ReadPhase1 reads a contribution file of phase 1 of the domain size n. The size of the file is checked before it is read (a file of
// another size, a huge file or a device is refused without reading it), and then the N inside it.
func ReadPhase1(path string, n uint64) (*mpc.Phase1, error) {
	size, _, err := phase1Size(n)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || (st.Size() != size && st.Size() != size-challengeLen+1) {
		return nil, fmt.Errorf("%w: %d bytes, expected %d", ErrFileSize, st.Size(), size)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return DecodePhase1(raw, n)
}

// DecodePhase1 is ReadPhase1 for bytes. The empty phase 1 (the start of the chain, with no challenge) is one byte shorter.
func DecodePhase1(raw []byte, n uint64) (*mpc.Phase1, error) {
	size, off, err := phase1Size(n)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) != size && int64(len(raw)) != size-challengeLen+1 {
		return nil, fmt.Errorf("%w: %d bytes, expected %d", ErrFileSize, len(raw), size)
	}
	var got uint64
	for _, b := range raw[off : off+8] {
		got = got<<8 | uint64(b)
	}
	if got != n {
		return nil, fmt.Errorf("%w: it says %d, the ceremony is of %d", ErrFileN, got, n)
	}
	p := new(mpc.Phase1)
	if _, err := p.ReadFrom(bytes.NewReader(raw)); err != nil {
		return nil, fmt.Errorf("ceremony: reading a phase 1 file: %w", err)
	}
	return p, nil
}

// WritePhase1 writes a contribution file.
func WritePhase1(path string, p *mpc.Phase1) error { return writeTo(path, p) }

func writeTo(path string, w io.WriterTo) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // never over a file of the transcript
	if err != nil {
		return err
	}
	if _, err := w.WriteTo(f); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// WriteFileNew writes a file which does not exist: a file of a ceremony is never written over.
func WriteFileNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// ContributePhase1 reads a file, adds the randomness of this party and writes the next file. If prev is not empty it is the file before
// `in`, and the step prev -> in is verified first (a contributor checks the work of the one before it).
func ContributePhase1(in, out, prev string, n uint64) (inHash, outHash string, err error) {
	p, err := ReadPhase1(in, n)
	if err != nil {
		return "", "", err
	}
	if prev != "" {
		before, err := ReadPhase1(prev, n)
		if err != nil {
			return "", "", err
		}
		if err := before.Verify(p); err != nil {
			return "", "", fmt.Errorf("ceremony: the step before this one does not verify: %w", err)
		}
		if p, err = ReadPhase1(in, n); err != nil { // Verify fills the challenge of the file it checks: read it again as it is
			return "", "", err
		}
	}
	p.Contribute()
	if err := WritePhase1(out, p); err != nil {
		return "", "", err
	}
	if inHash, err = SHA256(in); err != nil {
		return "", "", err
	}
	outHash, err = SHA256(out)
	return inHash, outHash, err
}

// SealPhase1 verifies the whole chain of phase 1 from the empty start, applies the beacon and returns the commons: the powers of tau
// every circuit of the chain uses. files are the contributions in order.
func SealPhase1(files []string, n uint64, beacon []byte) (mpc.SrsCommons, error) {
	if len(beacon) < MinBeacon {
		return mpc.SrsCommons{}, ErrBeacon
	}
	if len(files) == 0 {
		return mpc.SrsCommons{}, errors.New("ceremony: a phase 1 with no contribution has no secret in it")
	}
	var chain []*mpc.Phase1
	for _, f := range files {
		p, err := ReadPhase1(f, n)
		if err != nil {
			return mpc.SrsCommons{}, fmt.Errorf("%s: %w", f, err)
		}
		chain = append(chain, p)
	}
	return mpc.VerifyPhase1(n, beacon, chain...)
}

// WriteCommons writes the sealed phase 1.
func WriteCommons(path string, c *mpc.SrsCommons) error { return writeTo(path, c) }

// ReadCommons reads the sealed phase 1 of the domain size n (the size of the file is checked before the library allocates).
func ReadCommons(path string, n uint64) (*mpc.SrsCommons, error) {
	if err := checkN(n); err != nil {
		return nil, err
	}
	empty, err := mpc.VerifyPhase1(n, make([]byte, MinBeacon))
	if err != nil {
		return nil, err
	}
	var want counter
	if _, err := empty.WriteTo(&want); err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() != want.n {
		return nil, fmt.Errorf("%w: %d bytes, expected %d", ErrFileSize, st.Size(), want.n)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var got uint64
	for _, b := range raw[:8] {
		got = got<<8 | uint64(b)
	}
	if got != n {
		return nil, fmt.Errorf("%w: it says %d, the ceremony is of %d", ErrFileN, got, n)
	}
	c := new(mpc.SrsCommons)
	if _, err := c.ReadFrom(bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	return c, nil
}

// ---------------------------------------------------------------------------------------------------------------------------------
// Phase 2

// Compiled is a circuit of the chain compiled from the pinned sources: its constraint system and the hash of it.
type Compiled struct {
	Spec   circuit.Spec
	R1CS   *cs.R1CS
	Sha256 string // of the serialised constraint system: two machines which compile the same sources with the same gnark get the same
}

// Compile compiles a circuit of the chain by name. The constraint system is never read from a file.
func Compile(name string) (*Compiled, error) {
	for _, s := range circuit.Specs {
		if s.Name != name {
			continue
		}
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, s.New())
		if err != nil {
			return nil, err
		}
		r, ok := ccs.(*cs.R1CS)
		if !ok {
			return nil, fmt.Errorf("ceremony: %T is not an R1CS", ccs)
		}
		h := sha256.New()
		if _, err := r.WriteTo(h); err != nil {
			return nil, err
		}
		return &Compiled{Spec: s, R1CS: r, Sha256: hex.EncodeToString(h.Sum(nil))}, nil
	}
	return nil, fmt.Errorf("ceremony: no circuit named %q", name)
}

// recoverErr turns a panic of the library (it panics on a circuit larger than the domain, for one) into an error.
func recoverErr(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("ceremony: %v", r)
	}
}

// StartPhase2 is the start of the chain of a circuit: the phase 2 before any contribution, made from the sealed phase 1 and the
// constraint system. It also gives the evaluations, which every later step needs again (they are not serialised: recompute them).
func StartPhase2(c *Compiled, commons *mpc.SrsCommons) (p *mpc.Phase2, evals mpc.Phase2Evaluations, err error) {
	defer recoverErr(&err)
	if uint64(c.R1CS.GetNbConstraints()) > uint64(len(commons.G1.AlphaTau)) {
		return nil, evals, fmt.Errorf("ceremony: the circuit %s has %d constraints, more than the domain %d", c.Spec.Name, c.R1CS.GetNbConstraints(), len(commons.G1.AlphaTau))
	}
	p = new(mpc.Phase2)
	evals = p.Initialize(c.R1CS, commons)
	return p, evals, nil
}

// WritePhase2 writes a phase 2 file (the start of a chain, or a contribution).
func WritePhase2(path string, p *mpc.Phase2) error { return writeTo(path, p) }

// ReadPhase2 reads a phase 2 file of the chain whose start is start. The file must have the size of this circuit's files, and the
// lengths which the file states for its lists (the library allocates them before it reads the points) must be the start's: a file
// of another circuit or another domain, or one which states a length of four billion points, is refused before the library reads it.
func ReadPhase2(path string, start *mpc.Phase2) (*mpc.Phase2, error) {
	anchor, err := Phase2Anchor(start)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || (st.Size() != anchor && st.Size() != anchor-1+challengeLen) {
		return nil, fmt.Errorf("%w: %d bytes, expected %d", ErrFileSize, st.Size(), anchor-1+challengeLen)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := checkPhase2Lengths(f, start); err != nil {
		return nil, err
	}
	p := new(mpc.Phase2)
	if _, err := p.ReadFrom(f); err != nil {
		return nil, fmt.Errorf("ceremony: reading a phase 2 file: %w", err)
	}
	return p, nil
}

// The layout of a phase 2 file (gnark mpcsetup, marshal.go): the number of commitments (2 bytes), delta in G1 (32, compressed), the list
// PKK (4 bytes of length, 32 per point), the list Z (the same), delta in G2 (64), one list of G1 points for each commitment (the same),
// the sigma points in G2 (64 each, no length), the proofs and the challenge. Only the lists have a length which is read before the
// points, and so only they are checked here.
const (
	g1Size = 32
	g2Size = 64
)

func checkPhase2Lengths(f *os.File, start *mpc.Phase2) error {
	g := &start.Parameters
	var b [4]byte
	at := func(off int64, n int) ([]byte, error) {
		if _, err := f.ReadAt(b[:n], off); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrFileSize, err)
		}
		return b[:n], nil
	}
	raw, err := at(0, 2)
	if err != nil {
		return err
	}
	if int(raw[0])<<8|int(raw[1]) != len(g.G2.Sigma) {
		return fmt.Errorf("%w: the number of commitments is not the circuit's", ErrFileSize)
	}
	off := int64(2 + g1Size)
	lists := []int{len(g.G1.PKK), len(g.G1.Z)}
	for i := range g.G1.SigmaCKK {
		lists = append(lists, len(g.G1.SigmaCKK[i]))
	}
	for i, want := range lists {
		if i == 2 {
			off += g2Size // delta in G2 sits between Z and the lists of the commitments
		}
		raw, err := at(off, 4)
		if err != nil {
			return err
		}
		got := uint64(raw[0])<<24 | uint64(raw[1])<<16 | uint64(raw[2])<<8 | uint64(raw[3])
		if got != uint64(want) {
			return fmt.Errorf("%w: a list says %d points, the circuit's has %d", ErrFileSize, got, want)
		}
		off += 4 + int64(want)*g1Size
	}
	return nil
}

// Phase2Anchor is the size of the file of the start of the chain of a circuit (a contribution file has the same size, plus the challenge).
func Phase2Anchor(p *mpc.Phase2) (int64, error) {
	var c counter
	if _, err := p.WriteTo(&c); err != nil {
		return 0, err
	}
	return c.n, nil
}

// ContributePhase2 adds the randomness of this party to a phase 2 file of the chain whose start is start. If prev is not empty it is
// the file before `in`, and the step prev -> in is verified first (as in phase 1).
func ContributePhase2(in, out, prev string, start *mpc.Phase2) (inHash, outHash string, err error) {
	defer recoverErr(&err)
	p, err := ReadPhase2(in, start)
	if err != nil {
		return "", "", err
	}
	if prev != "" {
		before, err := ReadPhase2(prev, start)
		if err != nil {
			return "", "", err
		}
		if err := before.Verify(p); err != nil {
			return "", "", fmt.Errorf("ceremony: the step before this one does not verify: %w", err)
		}
		if p, err = ReadPhase2(in, start); err != nil { // Verify fills the challenge of the file it checks: read it again as it is
			return "", "", err
		}
	}
	p.Contribute()
	if err := writeTo(out, p); err != nil {
		return "", "", err
	}
	if inHash, err = SHA256(in); err != nil {
		return "", "", err
	}
	outHash, err = SHA256(out)
	return inHash, outHash, err
}

// Keys are the keys a ceremony made for a circuit.
type Keys struct {
	PK groth16.ProvingKey
	VK groth16.VerifyingKey
}

// SealPhase2 verifies the chain of phase 2 of a circuit from its start (made again here), applies the beacon and returns the keys. files
// are the contributions in order. The beacon must differ from the one which sealed phase 1.
func SealPhase2(c *Compiled, commons *mpc.SrsCommons, files []string, beacon1, beacon2 []byte) (k *Keys, err error) {
	defer recoverErr(&err)
	if len(beacon2) < MinBeacon {
		return nil, ErrBeacon
	}
	if bytes.Equal(beacon1, beacon2) {
		return nil, ErrSameBeacon
	}
	if len(files) == 0 {
		return nil, errors.New("ceremony: a phase 2 with no contribution has no secret in it")
	}
	start, _, err := StartPhase2(c, commons)
	if err != nil {
		return nil, err
	}
	var chain []*mpc.Phase2
	for _, f := range files {
		p, err := ReadPhase2(f, start)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		chain = append(chain, p)
	}
	pk, vk, err := mpc.VerifyPhase2(c.R1CS, commons, beacon2, chain...)
	if err != nil {
		return nil, err
	}
	if err := checkVK(vk); err != nil {
		return nil, err
	}
	return &Keys{PK: pk, VK: vk}, nil
}

func checkVK(vk groth16.VerifyingKey) error {
	v, ok := vk.(*groth16bn.VerifyingKey)
	if !ok {
		return fmt.Errorf("ceremony: %T is not a bn254 verifying key", vk)
	}
	if len(v.CommitmentKeys) != 0 || len(v.PublicAndCommitmentCommitted) != 0 {
		return ErrCommitment
	}
	return nil
}

// NodeVK is the verifying key as the node reads it from the genesis (stageb.ParseVerifyingKey): alpha (G1, 64 bytes), beta, gamma and
// delta (G2, 128 bytes each), then one G1 point for the constant one and one for each public input.
func NodeVK(vk groth16.VerifyingKey) ([]byte, error) {
	if err := checkVK(vk); err != nil {
		return nil, err
	}
	v := vk.(*groth16bn.VerifyingKey)
	var out []byte
	a := v.G1.Alpha.RawBytes()
	out = append(out, a[:]...)
	for _, p := range []interface{ RawBytes() [128]byte }{&v.G2.Beta, &v.G2.Gamma, &v.G2.Delta} {
		b := p.RawBytes()
		out = append(out, b[:]...)
	}
	for i := range v.G1.K {
		k := v.G1.K[i].RawBytes()
		out = append(out, k[:]...)
	}
	return out, nil
}
