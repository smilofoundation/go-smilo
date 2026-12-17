package wallet

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"
	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// single party keys of the five circuits, made once: the tests here are about the wallet's witnesses and refusals; the proofs
// go through the node's ledger in the node's test (TestWalletScenarioIsAcceptedByTheLedger).
var testProver *Prover

func TestMain(m *testing.M) {
	testProver = &Prover{}
	for _, spec := range circuit.Specs {
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, spec.New())
		if err != nil {
			panic(err)
		}
		pk, _, err := groth16.Setup(ccs)
		if err != nil {
			panic(err)
		}
		testProver.With(spec.Name, ccs, pk)
	}
	os.Exit(m.Run())
}

// testChain: seven seats, a seat A with a key of the term 0 judged with a penalty, a seat B with a key of the term 0 judged with a reward,
// a seat C with a key of the term 5 which is not judged, a seat D with two keys, one judged and one not; the terms 0 and 1 have lists.
func testChain(t testing.TB) (*Chain, map[string]*Seat) {
	seats := map[string]*Seat{
		"A": {Nk: Hex(fe(11)), Rho: Hex(fe(21)), Bal: "1000000", Born: 0, Kh: [2]string{Hex(fe(9001)), ""}, T: [2]uint64{0, 0}},
		"B": {Nk: Hex(fe(12)), Rho: Hex(fe(22)), Bal: "1000000", Born: 0, Kh: [2]string{Hex(fe(9002)), ""}, T: [2]uint64{0, 0}},
		"C": {Nk: Hex(fe(13)), Rho: Hex(fe(23)), Bal: "1000000", Born: 0, Kh: [2]string{"", Hex(fe(9003))}, T: [2]uint64{0, 5}},
		"D": {Nk: Hex(fe(14)), Rho: Hex(fe(24)), Bal: "1000000", Born: 0, Kh: [2]string{Hex(fe(9004)), Hex(fe(9005))}, T: [2]uint64{1, 5}},
		"E": {Nk: Hex(fe(15)), Rho: Hex(fe(25)), Bal: "900000", Born: 0, Kh: [2]string{Hex(fe(9006)), ""}, T: [2]uint64{0, 0}},  // under the floor after the fee
		"F": {Nk: Hex(fe(16)), Rho: Hex(fe(26)), Bal: "1000000", Born: 2, Kh: [2]string{Hex(fe(9007)), ""}, T: [2]uint64{2, 0}}, // born in a term not judged
	}
	var notes []string
	for _, k := range []string{"A", "B", "C", "D", "E", "F"} {
		c, err := seats[k].Commit()
		require.NoError(t, err)
		notes = append(notes, Hex(c))
	}
	c := &Chain{Domain: Hex(fe(77)), SeatSize: "1000000", SeatFloor: "800000", RelayFee: "1000", Term: 2, RegTerm: 3, JudgedCount: 2, Notes: notes,
		Lists: [][]Record{
			{{KeyHash: Hex(fe(5)), Reward: "0", Rate: 0}, {KeyHash: Hex(fe(9001)), Reward: "100", Rate: 500}, {KeyHash: Hex(fe(9002)), Reward: "5000", Rate: 0}, {KeyHash: Hex(fe(9006)), Reward: "0", Rate: 1500}},
			{{KeyHash: Hex(fe(9004)), Reward: "7", Rate: 1000}},
		}}
	acc, err := c.Check()
	require.NoError(t, err)
	c.VerdictAcc = Hex(acc)
	return c, seats
}

var relayer = [20]byte{0xab, 0xc0}

func TestProvesTheFiveOperations(t *testing.T) {
	c, seats := testChain(t)

	d, err := testProver.ProveDeposit(c, fe(31), [20]byte{0xde, 0xad}, 5, 0)
	require.NoError(t, err)
	require.Len(t, d.Body, 32+ProofSize)
	require.Equal(t, "1000000", d.Seat.Bal)
	require.Equal(t, uint64(2), d.Seat.Born)

	reg, prep, err := testProver.ProveRegister(c, seats["A"], NewKey{KeyHash: fe(4242), Term: 3}, relayer, 0)
	require.NoError(t, err)
	require.Len(t, reg.Proof, ProofSize)
	// the verdict: 1,000,000 - floor(1,000,000 * 500 / 10,000) + 100, then the fee
	require.Equal(t, "949100", reg.Seat.Bal)
	require.Equal(t, [2]string{Hex(fe(0)), Hex(fe(4242))}, reg.Seat.Kh, "no key is carried: the first slot is empty")
	require.Equal(t, [2]uint64{0, 3}, reg.Seat.T)
	require.Equal(t, reg.Nullifier, prep.Nullifier)
	require.Equal(t, uint64(3), prep.Term)

	ex, err := testProver.ProveExit(c, seats["B"], relayer, 0)
	require.NoError(t, err)
	require.Len(t, ex.Body, 3*32+ProofSize)
	require.Equal(t, "1004000", ex.Value.Value, "a reward of 5,000 and a fee of 1,000")

	bd, err := testProver.ProveBond(c, ex.Value, relayer, 0)
	require.Error(t, err, "the value note of the exit is not in the tree yet")
	_ = bd
	c.Notes = append(c.Notes, mustCommit(t, ex.Value))
	bd, err = testProver.ProveBond(c, ex.Value, relayer, 0)
	require.NoError(t, err)
	require.Len(t, bd.Body, 4*32+ProofSize)
	require.Equal(t, "3000", bd.Value.Value, "1,004,000 less the seat and the fee")
	require.Equal(t, uint64(2), bd.Seat.Born)

	c.Notes = append(c.Notes, mustCommit(t, bd.Seat), mustCommit(t, bd.Value))
	un, err := testProver.ProveUnshield(c, bd.Value, big.NewInt(1500), [20]byte{1}, relayer, 0)
	require.NoError(t, err)
	require.Len(t, un.Body, 4*32+20+ProofSize)
	require.Equal(t, "500", un.Value.Value)

	// a seat with a carried key registers: D has a judged key (term 1: rate 10%, reward 7) and one of the term 5 (not judged)
	reg, _, err = testProver.ProveRegister(c, seats["D"], NewKey{KeyHash: fe(4243), Term: 6}, relayer, 0)
	require.NoError(t, err)
	require.Equal(t, [2]string{Hex(fe(9005)), Hex(fe(4243))}, reg.Seat.Kh, "the unjudged key of the slot 1 is carried, first")
	require.Equal(t, [2]uint64{5, 6}, reg.Seat.T)
	require.Equal(t, "899007", reg.Seat.Bal, "1,000,000 - 100,000 + 7 - 1,000")
}

type committer interface{ Commit() (fr.Element, error) }

func mustCommit(t testing.TB, c committer) string {
	e, err := c.Commit()
	require.NoError(t, err)
	return Hex(e)
}

func TestRefusesWhatTheCircuitsWouldRefuse(t *testing.T) {
	c, seats := testChain(t)
	check := func(name string, err error, want string) {
		t.Helper()
		require.Error(t, err, name)
		require.Contains(t, err.Error(), want, name)
	}

	// a note which is not in the tree
	stranger := &Seat{Nk: Hex(fe(99)), Rho: Hex(fe(98)), Bal: "1000000"}
	_, _, err := testProver.ProveRegister(c, stranger, NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	check("a note which is not in the tree", err, "is not among the first")
	_, err = testProver.ProveExit(c, stranger, relayer, 0)
	check("an exit of a stranger", err, "is not among the first")
	// a note which is in the tree but after the root named: the root of the first 3 leaves does not hold the fourth
	_, _, err = testProver.ProveRegister(c, seats["D"], NewKey{KeyHash: fe(1), Term: 6}, relayer, 3)
	check("a root from before the note", err, "is not among the first 3")
	// a root of the future
	_, _, err = testProver.ProveRegister(c, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 99)
	check("a root of the future", err, "the chain data has")

	// the key of the note has no record in its list: the data are not the chain's
	bad := *c
	bad.Lists = [][]Record{c.Lists[0][:1], c.Lists[1]}
	acc, err := bad.Check()
	require.NoError(t, err)
	bad.VerdictAcc = Hex(acc)
	_, _, err = testProver.ProveRegister(&bad, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	check("no record for the key", err, "has no record for the key")
	// lists of another chain: the accumulator the node says is not the one they make
	bad2 := *c
	bad2.VerdictAcc = Hex(fe(5))
	_, _, err = testProver.ProveRegister(&bad2, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	check("another accumulator", err, "accumulator")
	// the number of lists must be the judged count
	bad3 := *c
	bad3.JudgedCount = 3
	_, _, err = testProver.ProveRegister(&bad3, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	check("a list is missing", err, "lists for")

	// exit: a key not judged, a seat born in a term whose list is not out
	_, err = testProver.ProveExit(c, seats["C"], relayer, 0)
	check("an exit with an unjudged key", err, "has no verdict yet")
	_, err = testProver.ProveExit(c, seats["D"], relayer, 0)
	check("an exit with one unjudged key", err, "has no verdict yet")
	// a seat with no key which is born in the term not judged
	young := &Seat{Nk: Hex(fe(61)), Rho: Hex(fe(62)), Bal: "1000000", Born: 2}
	c2, _ := testChain(t)
	c2.Notes = append(c2.Notes, mustCommit(t, young))
	_, err = testProver.ProveExit(c2, young, relayer, 0)
	check("an exit before the list of its birth", err, "its verdict list is not out yet")

	// register: two unjudged keys, the floor, the new key the carried one, a term which is not after the keys
	twoOpen := &Seat{Nk: Hex(fe(71)), Rho: Hex(fe(72)), Bal: "1000000", Kh: [2]string{Hex(fe(9101)), Hex(fe(9102))}, T: [2]uint64{4, 5}}
	c2.Notes = append(c2.Notes, mustCommit(t, twoOpen))
	_, _, err = testProver.ProveRegister(c2, twoOpen, NewKey{KeyHash: fe(1), Term: 6}, relayer, 0)
	check("two unjudged keys", err, "cannot register")
	_, _, err = testProver.ProveRegister(c, seats["E"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	check("under the floor", err, "under the seat floor")
	_, _, err = testProver.ProveRegister(c, seats["D"], NewKey{KeyHash: fe(9005), Term: 6}, relayer, 0)
	check("the carried key again", err, "a key is used once")
	_, _, err = testProver.ProveRegister(c, seats["D"], NewKey{KeyHash: fe(1), Term: 5}, relayer, 0)
	check("a term which is not after the keys", err, "is not after")
	_, _, err = testProver.ProveRegister(c, seats["A"], NewKey{}, relayer, 0)
	check("a zero key", err, "is zero")

	// bond and unshield: a value which is too low
	small := &Value{Nk: Hex(fe(81)), Rho: Hex(fe(82)), Value: "1000500"}
	c.Notes = append(c.Notes, mustCommit(t, small))
	_, err = testProver.ProveBond(c, small, relayer, 0)
	check("a value under the seat and the fee", err, "under the seat size and the fee")
	_, err = testProver.ProveUnshield(c, small, big.NewInt(1000000), [20]byte{1}, relayer, 0)
	check("an amount and a fee over the value", err, "under the amount and the fee")
	_, err = testProver.ProveUnshield(c, small, new(big.Int).Lsh(big.NewInt(1), 96), [20]byte{1}, relayer, 0)
	check("an amount of 97 bits", err, "below 2^96")
	// a note of another kind: a value note is not a seat and a seat is not a value note
	_, err = testProver.ProveBond(c, &Value{Nk: seats["A"].Nk, Rho: seats["A"].Rho, Value: seats["A"].Bal}, relayer, 0)
	check("a seat as a value note", err, "is not among the first")

	// a key of another circuit does not prove
	wrong := (&Prover{}).With("exit", testProver.c["exit"].ccs, testProver.c["deposit"].pk)
	_, err = wrong.ProveExit(c, seats["B"], relayer, 0)
	require.Error(t, err, "the proving key of another circuit")
	_, err = (&Prover{}).ProveExit(c, seats["B"], relayer, 0)
	check("no key", err, "no key for")

	// a field element which is not canonical, and a balance which is not a number
	_, err = ParseElem("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
	require.Error(t, err)
	_, err = ParseElem("0x01")
	require.Error(t, err)
	_, err = parseBal("-1")
	require.Error(t, err)
	_, err = parseBal(new(big.Int).Lsh(big.NewInt(1), 96).String())
	require.Error(t, err)
}

// A proof of a root of an earlier time: the wallet proves at the root of the first N leaves, so a proof made while the chain grew still
// names a root the chain sealed.
func TestProvesAtAnEarlierRoot(t *testing.T) {
	c, seats := testChain(t)
	v, err := c.view()
	require.NoError(t, err)
	early := v.tree.RootAt(6)
	for i := 0; i < 3; i++ {
		c.Notes = append(c.Notes, Hex(circuit.Hash(fe(500), fe(uint64(i)))))
	}
	res, _, err := testProver.ProveRegister(c, seats["A"], NewKey{KeyHash: fe(4242), Term: 3}, relayer, 6)
	require.NoError(t, err)
	require.Equal(t, Hex(early), res.NoteRoot)
	res2, _, err := testProver.ProveRegister(c, seats["A"], NewKey{KeyHash: fe(4242), Term: 3}, relayer, 0)
	require.NoError(t, err)
	require.NotEqual(t, res.NoteRoot, res2.NoteRoot)
	root9, err := c.NoteRoot()
	require.NoError(t, err)
	require.Equal(t, Hex(root9), res2.NoteRoot)
}

// The notes: the commitment and the nullifier are the hashes of the document, the nullifier depends on the domain, and a value note and
// a seat note with the same secret and rho are different leaves.
func TestNotesCommitmentsAndNullifiers(t *testing.T) {
	s := &Seat{Nk: Hex(fe(1)), Rho: Hex(fe(2)), Bal: "10", Born: 3, Kh: [2]string{Hex(fe(4)), Hex(fe(5))}, T: [2]uint64{6, 7}}
	owner := circuit.Hash(fe(3), fe(1))
	want := circuit.Hash(fe(1), owner, fe(2), fe(10), fe(3), fe(4), fe(6), fe(5), fe(7))
	got, err := s.Commit()
	require.NoError(t, err)
	require.Equal(t, want, got)
	nf, err := s.Nullifier(fe(9))
	require.NoError(t, err)
	require.Equal(t, circuit.Hash(fe(2), fe(1), fe(2), fe(9)), nf)
	nf2, err := s.Nullifier(fe(10))
	require.NoError(t, err)
	require.NotEqual(t, nf, nf2, "another chain, another nullifier")

	v := &Value{Nk: Hex(fe(1)), Rho: Hex(fe(2)), Value: "10"}
	vc, err := v.Commit()
	require.NoError(t, err)
	require.Equal(t, circuit.Hash(fe(6), owner, fe(2), fe(10)), vc)
	require.NotEqual(t, got, vc)
	vn, err := v.Nullifier(fe(9))
	require.NoError(t, err)
	require.Equal(t, nf, vn, "the nullifier is the one formula of nk, rho and the domain")

	// the empty slots: a seat with no key has zero keys and terms in its hash
	e := &Seat{Nk: Hex(fe(1)), Rho: Hex(fe(2)), Bal: "10", Born: 3}
	ec, err := e.Commit()
	require.NoError(t, err)
	require.Equal(t, circuit.Hash(fe(1), owner, fe(2), fe(10), fe(3), fe(0), fe(0), fe(0), fe(0)), ec)
	// a bad note is refused, not hashed
	_, err = (&Seat{Nk: "0x01", Rho: Hex(fe(2)), Bal: "10"}).Commit()
	require.Error(t, err)
	_, err = (&Value{Nk: Hex(fe(1)), Rho: Hex(fe(2)), Value: "x"}).Commit()
	require.Error(t, err)
}

func TestDepositRhoIsTheNodes(t *testing.T) {
	for _, c := range []struct {
		origin       string
		nonce, index uint64
		rho          string
	}{
		{"00000000000000000000000000000000000000de", 0, 0, "21e105adbc039796e25c6cd6347edfd5c54cc4a511603451bd63fd90a5dfc3bd"},
		{"00de0000000000000000000000000000000000ad", 5, 0, "27c94dbf45ea0a459df483d1513bf69e1f3f9ede63839c6ae7cf399a038427f7"},
		{"ffffffffffffffffffffffffffffffffffffffff", 18446744073709551615, 3, "25d30b4b047f436d600b1093d9069f62c6fd4667f0382d852e8ed7fd44b954e4"},
		{"0102030405060708090a0b0c0d0e0f1011121314", 7, 1, "1eceaa34cc20a804f49631ecfbd81923c1efab0a843df0feda321d5cddb6f8b2"},
	} {
		b20, err := hex.DecodeString(c.origin)
		require.NoError(t, err)
		var o [20]byte
		copy(o[:], b20)
		r := DepositRho(o, c.nonce, c.index)
		b := r.Bytes()
		require.Equal(t, c.rho, fmt.Sprintf("%x", b[:]))
	}
}

// The edges which the refusals above do not reach: a rate of exactly 10000 is a whole penalty and 10001 is not a rate, a key twice in a
// list is refused (the settlement gives each key one leaf), a fee of 64 bits, two keys of the same term, a balance exactly at the floor,
// and a proving key of another circuit which has the same domain as the right one.
func TestEdges(t *testing.T) {
	c, seats := testChain(t)
	rebuild := func(c *Chain) {
		acc, err := c.Check()
		require.NoError(t, err)
		c.VerdictAcc = Hex(acc)
	}
	// a rate of 10000: the whole balance is the penalty and nothing is left for the fee (a rate which the settlement may write)
	full := *c
	full.Lists = [][]Record{{{KeyHash: Hex(fe(9001)), Reward: "0", Rate: 10000}}, c.Lists[1]}
	rebuild(&full)
	_, _, err := testProver.ProveRegister(&full, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot pay the fee")
	over := full
	over.Lists = [][]Record{{{KeyHash: Hex(fe(9001)), Reward: "0", Rate: 10001}}, c.Lists[1]}
	_, err = (&over).Check()
	require.Error(t, err, "a rate above 10000 is not a rate")

	// a key twice in a list
	twice := *c
	twice.Lists = [][]Record{{c.Lists[0][1], c.Lists[0][1]}, c.Lists[1]}
	rebuild(&twice)
	_, _, err = testProver.ProveRegister(&twice, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "twice in the list")

	// a fee of 2^64
	fat := *c
	fat.RelayFee = new(big.Int).Lsh(big.NewInt(1), 64).String()
	_, _, err = testProver.ProveRegister(&fat, seats["A"], NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "2^64")

	// two keys of one term in a note: the terms must be in order
	same := &Seat{Nk: Hex(fe(91)), Rho: Hex(fe(92)), Bal: "1000000", Kh: [2]string{Hex(fe(9201)), Hex(fe(9202))}, T: [2]uint64{5, 5}}
	c2, _ := testChain(t)
	c2.Notes = append(c2.Notes, mustCommit(t, same))
	_, _, err = testProver.ProveRegister(c2, same, NewKey{KeyHash: fe(1), Term: 6}, relayer, 0)
	require.Error(t, err)

	// both keys judged in the same term: the circuit takes them in the order of the slots and wants the terms to rise
	both := &Seat{Nk: Hex(fe(95)), Rho: Hex(fe(96)), Bal: "1000000", Kh: [2]string{Hex(fe(9301)), Hex(fe(9302))}, T: [2]uint64{1, 1}}
	c4, _ := testChain(t)
	c4.Lists[1] = []Record{{KeyHash: Hex(fe(9301)), Reward: "0", Rate: 0}, {KeyHash: Hex(fe(9302)), Reward: "0", Rate: 0}}
	rebuild(c4)
	c4.Notes = append(c4.Notes, mustCommit(t, both))
	_, _, err = testProver.ProveRegister(c4, both, NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not in order")

	// a key which is the key of a slot (judged or not) is used already: the chain takes a key once
	for _, kh := range seats["A"].Kh {
		if kh == "" {
			continue
		}
		e, err := ParseElem(kh)
		require.NoError(t, err)
		_, _, err = testProver.ProveRegister(c, seats["A"], NewKey{KeyHash: e, Term: 3}, relayer, 0)
		require.Error(t, err)
		require.Contains(t, err.Error(), "a key is used once")
	}

	// a balance exactly at the floor registers (800,000 after the fee of 1,000)
	edge := &Seat{Nk: Hex(fe(93)), Rho: Hex(fe(94)), Bal: "801000"}
	c3, _ := testChain(t)
	c3.Notes = append(c3.Notes, mustCommit(t, edge))
	res, _, err := testProver.ProveRegister(c3, edge, NewKey{KeyHash: fe(1), Term: 3}, relayer, 0)
	require.NoError(t, err)
	require.Equal(t, "800000", res.Seat.Bal)

	// a key of another circuit with a domain as large as the right one: the number of wires tells
	other := (&Prover{}).With("exit", testProver.c["exit"].ccs, testProver.c["register"].pk)
	_, err = other.ProveExit(c, seats["B"], relayer, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "another circuit")
}

// A seat which holds no key at all (both slots empty: a genesis seat made with no key, and a seat which a deposit makes) registers a key
// and, in another note, exits; the live test of stage B does the same through running nodes.
func TestSeatWithNoKeyRegistersAndExits(t *testing.T) {
	c, _ := testChain(t)
	keyless := func(nk, rho uint64) *Seat {
		return &Seat{Nk: Hex(fe(nk)), Rho: Hex(fe(rho)), Bal: "1000000", Born: 0}
	}
	g1, g2 := keyless(41, 51), keyless(42, 52)
	c.Notes = append(c.Notes, mustCommit(t, g1), mustCommit(t, g2))

	reg, prep, err := testProver.ProveRegister(c, g1, NewKey{KeyHash: fe(6001), Term: 3}, relayer, 0)
	require.NoError(t, err)
	require.Equal(t, "999000", reg.Seat.Bal, "the seat pays the fee and nothing else: no verdict is applied")
	require.Equal(t, [2]string{Hex(fe(0)), Hex(fe(6001))}, reg.Seat.Kh)
	require.Equal(t, [2]uint64{0, 3}, reg.Seat.T)
	require.Equal(t, uint64(3), prep.Term)
	require.Equal(t, uint64(0), reg.Seat.Born, "born is carried unchanged")

	ex, err := testProver.ProveExit(c, g2, relayer, 0)
	require.NoError(t, err)
	require.Equal(t, "999000", ex.Value.Value, "the whole seat less the fee")

	// the seat which registered carries the key of the term 3 which is not judged: it cannot exit before that verdict
	c.Notes = append(c.Notes, mustCommit(t, reg.Seat))
	_, err = testProver.ProveExit(c, reg.Seat, relayer, 0)
	require.Error(t, err)
}
