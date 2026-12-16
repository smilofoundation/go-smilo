package stageb

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

var circuitNames = []string{"register", "deposit", "exit", "bond", "unshield"}

func loadKeys(t testing.TB) *Keys {
	var k [5]*VerifyingKey
	for i, n := range circuitNames {
		k[i], _, _ = loadNamed(t, n)
	}
	keys, err := NewKeys(k[0], k[1], k[2], k[3], k[4])
	require.NoError(t, err)
	return keys
}

// pinOf is the hash the fixtures carry (circuit/spec.go, Pin): the files of a circuit, each framed by its name and length.
func pinOf(t testing.TB, files []string) string {
	h := sha256.New()
	for _, f := range files {
		src, err := os.ReadFile("circuit/" + f)
		require.NoError(t, err)
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		h.Write(n[:])
		h.Write([]byte(f))
		binary.BigEndian.PutUint64(n[:], uint64(len(src)))
		h.Write(n[:])
		h.Write(src)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Each fixture is made for the circuit in the tree: a change of its source (or of the shared core) without `make zbft-stageb-fixtures`
// fails here, so the key and the proof do not go stale against a green build.
func TestFixturesAreOfTheCircuitsInTheTree(t *testing.T) {
	for _, n := range circuitNames {
		f := readFixture(t, n)
		require.Equal(t, n, f.Circuit)
		require.Equal(t, []string{"core.go", n + ".go"}, f.Files, "the files of the circuit %s", n)
		require.Equal(t, pinOf(t, f.Files), f.CircuitSHA256, "circuit/%s.go or circuit/core.go changed: run make zbft-stageb-fixtures", n)
	}
}

// The tags of the hashes are the same in the node and in the circuits (a circuit and the node which disagree on a tag disagree on the
// commitments).
func TestTagsAreTheSameInTheCircuitsAndTheNode(t *testing.T) {
	src, err := os.ReadFile("circuit/core.go")
	require.NoError(t, err)
	for name, v := range map[string]int{"DomNote": DomNote, "DomNullif": DomNullif, "DomOwner": DomOwner, "DomVerdict": DomVerdict,
		"DomValue": DomValue, "DomRho": DomRho, "DomBind": DomBind} {
		require.Contains(t, string(src), "\t"+name+" ", name)
		require.Regexp(t, `(?m)^\s*`+name+`\s*=\s*`+big.NewInt(int64(v)).String()+`\b`, string(src), name)
	}
}

func mustElem(t testing.TB, f fixture, name string) fr.Element {
	e, err := ElementFromBytes(unhex(t, f.Named[name]))
	require.NoError(t, err)
	return e
}
func mustBig(t testing.TB, f fixture, name string) *big.Int {
	return new(big.Int).SetBytes(unhex(t, f.Named[name]))
}
func mustAddr(t testing.TB, f fixture, name string) common.Address {
	b := unhex(t, f.Named[name])
	return common.BytesToAddress(b[12:])
}

// inputsOf builds the inputs struct of a circuit from the named values of its fixture.
func inputsOf(t testing.TB, name string, f fixture) (interface{ Vector() ([]*big.Int, error) }, func(k *Keys, p *Proof, in interface{}) error) {
	e := func(n string) fr.Element { return mustElem(t, f, n) }
	b := func(n string) *big.Int { return mustBig(t, f, n) }
	a := func(n string) common.Address { return mustAddr(t, f, n) }
	switch name {
	case "register":
		return &RegisterInputs{Nullifier: e("Nullifier"), NewCommit: e("NewCommit"), NewKeyHash: e("NewKeyHash"), NewTerm: b("NewTerm").Uint64(),
				NoteRoot: e("NoteRoot"), VerdictAcc: e("VerdictAcc"), JudgedCount: b("JudgedCount").Uint64(), Domain: e("Domain"), SeatFloor: b("SeatFloor"),
				Fee: b("Fee"), Relayer: a("Relayer")},
			func(k *Keys, p *Proof, in interface{}) error { return k.VerifyRegister(p, in.(*RegisterInputs)) }
	case "deposit":
		return &DepositInputs{Commit: e("Commit"), Rho: e("Rho"), SeatSize: b("SeatSize"), Born: b("Born").Uint64()},
			func(k *Keys, p *Proof, in interface{}) error { return k.VerifyDeposit(p, in.(*DepositInputs)) }
	case "exit":
		return &ExitInputs{Nullifier: e("Nullifier"), NewCommit: e("NewCommit"), NoteRoot: e("NoteRoot"), VerdictAcc: e("VerdictAcc"),
				JudgedCount: b("JudgedCount").Uint64(), Domain: e("Domain"), Fee: b("Fee"), Relayer: a("Relayer")},
			func(k *Keys, p *Proof, in interface{}) error { return k.VerifyExit(p, in.(*ExitInputs)) }
	case "bond":
		return &BondInputs{Nullifier: e("Nullifier"), NewSeat: e("NewSeat"), NewChange: e("NewChange"), NoteRoot: e("NoteRoot"), Domain: e("Domain"),
				Fee: b("Fee"), Relayer: a("Relayer"), Term: b("Term").Uint64(), SeatSize: b("SeatSize")},
			func(k *Keys, p *Proof, in interface{}) error { return k.VerifyBond(p, in.(*BondInputs)) }
	case "unshield":
		return &UnshieldInputs{Nullifier: e("Nullifier"), NewChange: e("NewChange"), NoteRoot: e("NoteRoot"), Domain: e("Domain"), Amount: b("Amount"),
				Address: a("Address"), Fee: b("Fee"), Relayer: a("Relayer")},
			func(k *Keys, p *Proof, in interface{}) error { return k.VerifyUnshield(p, in.(*UnshieldInputs)) }
	}
	t.Fatalf("no circuit %s", name)
	return nil, nil
}

// For every circuit: the inputs struct, filled from the named values of the fixture, gives the public vector of the proof in the order
// of the circuit, and the proof verifies through the typed key; the number of inputs is the one the node expects.
func TestInputsOfEveryCircuitFollowTheCircuit(t *testing.T) {
	keys := loadKeys(t)
	want := map[string]int{"register": NumRegisterInputs, "deposit": NumDepositInputs, "exit": NumExitInputs, "bond": NumBondInputs, "unshield": NumUnshieldInputs}
	for _, n := range circuitNames {
		f := readFixture(t, n)
		_, proof, public := loadNamed(t, n)
		in, verify := inputsOf(t, n, f)
		vec, err := in.Vector()
		require.NoError(t, err, n)
		require.Len(t, vec, want[n], n)
		require.Len(t, f.Order, want[n], n)
		for i := range vec {
			require.Equal(t, public[i].String(), vec[i].String(), "%s: public input %d (%s)", n, i, f.Order[i])
		}
		require.NoError(t, verify(keys, proof, in), n)
	}
}

// A proof made for one circuit is refused under the key of every other circuit, with the inputs of its own circuit and with the inputs
// of the other one (exit and unshield have the same number of inputs, so only the key tells them apart).
func TestAProofVerifiesUnderItsOwnKeyOnly(t *testing.T) {
	var vks [5]*VerifyingKey
	var proofs [5]*Proof
	var pubs [5][]*big.Int
	for i, n := range circuitNames {
		vks[i], proofs[i], pubs[i] = loadNamed(t, n)
	}
	for i := range circuitNames {
		for j := range circuitNames {
			// the public vector of the proof of i, handed to the key of j (same count or not)
			err := vks[j].Verify(proofs[i], pubs[i])
			if i == j {
				require.NoError(t, err, circuitNames[i])
			} else {
				require.Error(t, err, "the proof of %s under the key of %s", circuitNames[i], circuitNames[j])
			}
			if i != j && len(pubs[i]) == len(pubs[j]) {
				require.Error(t, vks[j].Verify(proofs[i], pubs[j]), "the proof of %s with the inputs of %s under the key of %s", circuitNames[i], circuitNames[j], circuitNames[j])
			}
		}
	}
}

func TestKeysAreChecked(t *testing.T) {
	var k [5]*VerifyingKey
	for i, n := range circuitNames {
		k[i], _, _ = loadNamed(t, n)
	}
	_, err := NewKeys(k[0], k[1], k[2], k[3], k[4])
	require.NoError(t, err)
	_, err = NewKeys(k[1], k[0], k[2], k[3], k[4])
	require.Error(t, err, "keys in the wrong places (the counts differ)")
	// exit and unshield have the same count, so NewKeys cannot tell them apart: the genesis names each key by its hash (task 8b), and
	// the test above shows that a proof of one is refused under the key of the other
	swapped, err := NewKeys(k[0], k[1], k[4], k[3], k[2])
	require.NoError(t, err)
	_, exitProof, _ := loadNamed(t, "exit")
	in, _ := inputsOf(t, "exit", readFixture(t, "exit"))
	require.Error(t, swapped.verify(2, swapped.exit, exitProof, in), "the exit proof under the unshield key")
}

func TestInputRangesAtTheirEdges(t *testing.T) {
	two := func(n uint) *big.Int { return new(big.Int).Lsh(big.NewInt(1), n) }
	minus1 := func(n uint) *big.Int { return new(big.Int).Sub(two(n), big.NewInt(1)) }
	bad := func(in interface{ Vector() ([]*big.Int, error) }, what string) {
		_, err := in.Vector()
		require.Error(t, err, what)
		require.True(t, errors.Is(err, ErrInputRange), what)
	}
	good := func(in interface{ Vector() ([]*big.Int, error) }, what string) {
		_, err := in.Vector()
		require.NoError(t, err, what)
	}
	reg := func(jc, term uint64) *RegisterInputs {
		return &RegisterInputs{JudgedCount: jc, NewTerm: term, SeatFloor: big.NewInt(1), Fee: big.NewInt(1)}
	}
	good(reg(MaxTerms, MaxTerms-1), "register at the edge")
	bad(reg(MaxTerms+1, 0), "register judged count 65537")
	bad(reg(0, MaxTerms), "register new term 65536")
	dep := func(size *big.Int, born uint64) *DepositInputs { return &DepositInputs{SeatSize: size, Born: born} }
	good(dep(minus1(96), MaxTerms-1), "deposit at the edge")
	bad(dep(two(96), 0), "deposit size 2^96")
	bad(dep(nil, 0), "deposit size nil")
	bad(dep(big.NewInt(-1), 0), "deposit size negative")
	bad(dep(big.NewInt(1), MaxTerms), "deposit born 65536")

	ex := func(jc uint64, fee *big.Int) *ExitInputs { return &ExitInputs{JudgedCount: jc, Fee: fee} }
	good(ex(MaxTerms, minus1(64)), "exit at the edge (a judged count of 65536: every term has a list)")
	bad(ex(MaxTerms+1, big.NewInt(0)), "exit judged count 65537")
	bad(ex(0, two(64)), "exit fee 2^64")
	bad(ex(0, nil), "exit fee nil")

	bo := func(term uint64, fee, size *big.Int) *BondInputs {
		return &BondInputs{Term: term, Fee: fee, SeatSize: size}
	}
	good(bo(MaxTerms-1, minus1(64), minus1(96)), "bond at the edge")
	bad(bo(MaxTerms, big.NewInt(0), big.NewInt(1)), "bond term 65536")
	bad(bo(0, two(64), big.NewInt(1)), "bond fee 2^64")
	bad(bo(0, big.NewInt(0), two(96)), "bond seat size 2^96")
	bad(bo(0, big.NewInt(0), nil), "bond seat size nil")

	un := func(amount, fee *big.Int) *UnshieldInputs { return &UnshieldInputs{Amount: amount, Fee: fee} }
	good(un(minus1(96), minus1(64)), "unshield at the edge")
	bad(un(two(96), big.NewInt(0)), "unshield amount 2^96")
	bad(un(big.NewInt(0), two(64)), "unshield fee 2^64")
	bad(un(nil, big.NewInt(0)), "unshield amount nil")

	var k [5]*VerifyingKey
	for i, n := range circuitNames {
		k[i], _, _ = loadNamed(t, n)
	}
	_, err := NewKeys(k[0], k[1], k[2], k[3], k[2])
	require.Error(t, err, "the exit key twice, as the unshield key (the same count)")
}

// A nil key set, a nil inputs pointer or a nil proof is an error, not a panic (the node validates blocks).
func TestVerifyRefusesNils(t *testing.T) {
	keys := loadKeys(t)
	_, proof, _ := loadNamed(t, "register")
	require.Error(t, (*Keys)(nil).VerifyRegister(proof, &RegisterInputs{}))
	require.Error(t, keys.VerifyRegister(proof, nil))
	require.Error(t, keys.VerifyDeposit(proof, nil))
	require.Error(t, keys.VerifyExit(proof, nil))
	require.Error(t, keys.VerifyBond(proof, nil))
	require.Error(t, keys.VerifyUnshield(proof, nil))
	require.Error(t, keys.VerifyRegister(nil, &RegisterInputs{SeatFloor: big.NewInt(0), Fee: big.NewInt(0)}))
	require.Error(t, (&Keys{}).VerifyExit(proof, &ExitInputs{Fee: big.NewInt(0)}))
}

// A statement which verified is kept: the same proof under the same inputs is not checked again (a pool, a pre-pass and a block meet it
// three times), another proof or another input is checked, and a failure is never kept.
func TestVerifiedStatementsAreCached(t *testing.T) {
	keys := loadKeys(t)
	_, proof, _ := loadNamed(t, "register")
	in, _ := inputsOf(t, "register", readFixture(t, "register"))
	reg := in.(*RegisterInputs)
	require.NoError(t, keys.VerifyRegister(proof, reg))
	require.Equal(t, uint64(1), keys.Checks())
	require.NoError(t, keys.VerifyRegister(proof, reg))
	require.Equal(t, uint64(1), keys.Checks(), "the second check is a hit")

	// another input: checked (and refused), and the refusal is not kept
	bad := *reg
	bad.Fee = new(big.Int).Add(reg.Fee, big.NewInt(1))
	require.Error(t, keys.VerifyRegister(proof, &bad))
	require.Equal(t, uint64(2), keys.Checks())
	require.Error(t, keys.VerifyRegister(proof, &bad))
	require.Equal(t, uint64(3), keys.Checks(), "a failure is checked again")

	// another proof (the points of another circuit's proof) is checked
	_, other, _ := loadNamed(t, "exit")
	require.Error(t, keys.VerifyRegister(other, reg))
	require.Equal(t, uint64(4), keys.Checks())

	// the same statement under another circuit (the proof of the register under the exit key, same inputs shape) is another statement
	require.Error(t, keys.VerifyExit(proof, &ExitInputs{}))

	// a fresh key set has an empty cache
	fresh := loadKeys(t)
	require.NoError(t, fresh.VerifyRegister(proof, reg))
	require.Equal(t, uint64(1), fresh.Checks())
	// nil arguments never panic and never enter the cache
	require.Error(t, keys.VerifyRegister(nil, reg))
	require.Error(t, keys.VerifyRegister(proof, nil))
}

// The cache is bounded: when it is full an entry goes, and a statement which was dropped is verified again (the answer does not change).
func TestVerifiedCacheIsBounded(t *testing.T) {
	keys := loadKeys(t)
	_, proof, _ := loadNamed(t, "register")
	in, _ := inputsOf(t, "register", readFixture(t, "register"))
	reg := in.(*RegisterInputs)
	require.NoError(t, keys.VerifyRegister(proof, reg))
	for i := 0; i < VerifiedCacheSize+10; i++ {
		var id [32]byte
		id[0], id[1], id[2] = byte(i), byte(i>>8), byte(i>>16)
		id[31] = 1
		keys.remember(id)
	}
	keys.mu.Lock()
	n := len(keys.verified)
	keys.mu.Unlock()
	require.LessOrEqual(t, n, VerifiedCacheSize)
	require.NoError(t, keys.VerifyRegister(proof, reg), "whether it was dropped or not, the answer is the same")
}
