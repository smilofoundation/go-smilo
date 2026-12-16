package ledger

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/params"
)

type fixture struct {
	Alpha, Beta, Gamma, Delta string
	K                         []string
	A, B, C                   string
}

func readFixture(t testing.TB, name string) fixture {
	raw, err := os.ReadFile("../testdata/" + name + ".json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	return f
}

func unhex(t testing.TB, s string) []byte {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func (f fixture) key(t testing.TB) *stageb.VerifyingKey {
	k := make([][]byte, len(f.K))
	for i, s := range f.K {
		k[i] = unhex(t, s)
	}
	vk, err := stageb.NewVerifyingKey(unhex(t, f.Alpha), unhex(t, f.Beta), unhex(t, f.Gamma), unhex(t, f.Delta), k)
	require.NoError(t, err)
	return vk
}

func (f fixture) proof(t testing.TB) *stageb.Proof {
	p, err := stageb.NewProof(append(append(unhex(t, f.A), unhex(t, f.B)...), unhex(t, f.C)...))
	require.NoError(t, err)
	return p
}

func realKeys(t testing.TB) *stageb.Keys {
	var k [5]*stageb.VerifyingKey
	for i, n := range []string{"register", "deposit", "exit", "bond", "unshield"} {
		k[i] = readFixture(t, n).key(t)
	}
	keys, err := stageb.NewKeys(k[0], k[1], k[2], k[3], k[4])
	require.NoError(t, err)
	return keys
}

// realEnv is a chain of the circuits of the fixtures: a seat of 1,000,000, a fee of 1,000, the chain 1337, and a note tree which holds
// the value note of the fixtures (1,500,000, nk 111, rho 222) at the index 12345, with zero notes before it: the tree of the fixture is
// the empty tree with that one leaf, and a zero leaf appended leaves the empty tree as it is.
func realEnv(t *testing.T) (*env, *Ledger, fr.Element) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1_000_000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(1000), SeatFloorBps: 8000, RegMargin: 5}
	p := staking.ParamsOf(chainID, z)
	db := newMem()
	staking.Init(db)
	l, err := New(db, p, realKeys(t))
	require.NoError(t, err)
	// no genesis notes (the tree of the fixture has one leaf): the counters say what seven seats would
	l.cnt.SetLive(7)
	require.NoError(t, l.cnt.AddShielded(big.NewInt(7_000_000)))
	l.domain = num2(1337) // the circuits of the fixtures name the domain 1337, not the hash of a chain
	var zero fr.Element
	for l.tree.Count() < 12345 {
		_, _, err := l.tree.Append(zero)
		require.NoError(t, err)
	}
	owner := stageb.Hash(num2(stageb.DomOwner), num2(111))
	var value fr.Element
	value.SetUint64(1_500_000)
	commit := stageb.Hash(num2(stageb.DomValue), owner, num2(222), value)
	_, root, err := l.tree.Append(commit)
	require.NoError(t, err)
	l.SealRoots()
	return &env{t, db, p, nil, l}, l, root
}

func num2(v uint64) fr.Element { var e fr.Element; e.SetUint64(v); return e }

func fixtureInput(t testing.TB, name, field string) common.Hash {
	raw, err := os.ReadFile("../testdata/" + name + ".json")
	require.NoError(t, err)
	var f struct{ Named map[string]string }
	require.NoError(t, json.Unmarshal(raw, &f))
	return common.BytesToHash(unhex(t, f.Named[field]))
}

// A bond and an unshield of the fixtures go through the ledger with their real proofs: the ledger builds the public inputs of the
// circuit from the state (domain of the chain, fee, the term, the seat size, the sealed root), and the proof of the circuit accepts them.
func TestRealProofsBondAndUnshield(t *testing.T) {
	e, l, root := realEnv(t)
	relayer := common.HexToAddress("0xabc")
	require.Equal(t, common.Hash(root.Bytes()), fixtureInput(t, "bond", "NoteRoot"), "the tree of the test is the tree of the fixture")

	// the term 7: a height of it, not in the margin of its end
	var height uint64
	for h := uint64(1); ; h++ {
		if e.p.TermOf(h) == 7 {
			height = h
			break
		}
	}
	bf := readFixture(t, "bond")
	res, err := l.Bond(&BondArgs{Nullifier: fixtureInput(t, "bond", "Nullifier"), NewSeat: fixtureInput(t, "bond", "NewSeat"),
		NewChange: fixtureInput(t, "bond", "NewChange"), NoteRoot: fixtureInput(t, "bond", "NoteRoot"), Proof: bf.proof(t)}, relayer, height)
	require.NoError(t, err)
	require.Len(t, res.Leaves, 2)
	require.Equal(t, uint64(8), l.Live())

	// the same proof for another relayer, another term or another fee does not verify
	e2, l2, _ := realEnv(t)
	_, err = l2.Bond(&BondArgs{Nullifier: fixtureInput(t, "bond", "Nullifier"), NewSeat: fixtureInput(t, "bond", "NewSeat"),
		NewChange: fixtureInput(t, "bond", "NewChange"), NoteRoot: fixtureInput(t, "bond", "NoteRoot"), Proof: bf.proof(t)}, common.HexToAddress("0xabd"), height)
	requireIs(t, err, ErrProof, "another relayer")
	var other uint64
	for h := uint64(1); ; h++ {
		if e2.p.TermOf(h) == 8 {
			other = h
			break
		}
	}
	_, err = l2.Bond(&BondArgs{Nullifier: fixtureInput(t, "bond", "Nullifier"), NewSeat: fixtureInput(t, "bond", "NewSeat"),
		NewChange: fixtureInput(t, "bond", "NewChange"), NoteRoot: fixtureInput(t, "bond", "NoteRoot"), Proof: bf.proof(t)}, relayer, other)
	requireIs(t, err, ErrProof, "another term")

	// the unshield: 400,000 to the address of the fixture
	e3, l3, _ := realEnv(t)
	_ = e3
	uf := readFixture(t, "unshield")
	to := common.BytesToAddress(unhex(t, "deadbeef0102030405060708090a0b0c0d0e0f10"))
	res, err = l3.Unshield(&UnshieldArgs{Nullifier: fixtureInput(t, "unshield", "Nullifier"), NewChange: fixtureInput(t, "unshield", "NewChange"),
		NoteRoot: fixtureInput(t, "unshield", "NoteRoot"), Amount: big.NewInt(400_000), Address: to, Proof: uf.proof(t)}, relayer)
	require.NoError(t, err)
	require.Equal(t, []Payout{{To: to, Amount: big.NewInt(400_000)}, {To: relayer, Amount: big.NewInt(1000)}}, res.Payouts)
	// the proof of an unshield of 400,000 does not pay 400,001, or someone else
	_, l4, _ := realEnv(t)
	_, err = l4.Unshield(&UnshieldArgs{Nullifier: fixtureInput(t, "unshield", "Nullifier"), NewChange: fixtureInput(t, "unshield", "NewChange"),
		NoteRoot: fixtureInput(t, "unshield", "NoteRoot"), Amount: big.NewInt(400_001), Address: to, Proof: uf.proof(t)}, relayer)
	requireIs(t, err, ErrProof)
	_, err = l4.Unshield(&UnshieldArgs{Nullifier: fixtureInput(t, "unshield", "Nullifier"), NewChange: fixtureInput(t, "unshield", "NewChange"),
		NoteRoot: fixtureInput(t, "unshield", "NoteRoot"), Amount: big.NewInt(400_000), Address: common.HexToAddress("0x1"), Proof: uf.proof(t)}, relayer)
	requireIs(t, err, ErrProof)
}

// The pre-pass and the execution make the same statement: with the real keys, the proof which Prepare verified is found in the cache when
// the operation runs (the number of pairing checks does not grow), and a proof for another relayer is not found there and fails.
func TestPreparedProofsAreFoundByTheExecution(t *testing.T) {
	_, l, _ := realEnv(t)
	keys := l.v.(*stageb.Keys)
	relayer := common.HexToAddress("0xabc")
	uf := readFixture(t, "unshield")
	to := common.BytesToAddress(unhex(t, "deadbeef0102030405060708090a0b0c0d0e0f10"))
	amount := make([]byte, 32)
	big.NewInt(400_000).FillBytes(amount)
	body := append(append(append(append(fixtureInput(t, "unshield", "Nullifier").Bytes(), fixtureInput(t, "unshield", "NewChange").Bytes()...),
		fixtureInput(t, "unshield", "NoteRoot").Bytes()...), amount...), to.Bytes()...)
	pb := append(append(unhex(t, uf.A), unhex(t, uf.B)...), unhex(t, uf.C)...)
	body = append(body, pb...)

	before := keys.Checks()
	check, err := l.Prepare(OpUnshield, body, relayer, 10)
	require.NoError(t, err)
	require.Equal(t, before, keys.Checks(), "Prepare reads the state and verifies nothing")
	require.NoError(t, check())
	require.Equal(t, before+1, keys.Checks())

	args, err := DecodeUnshield(body)
	require.NoError(t, err)
	_, err = l.Unshield(args, relayer)
	require.NoError(t, err)
	require.Equal(t, before+1, keys.Checks(), "the execution found the statement in the cache")

	// another relayer is another statement: not in the cache, and the proof does not verify
	_, l2, _ := realEnv(t)
	keys2 := l2.v.(*stageb.Keys)
	check, err = l2.Prepare(OpUnshield, body, common.HexToAddress("0xabd"), 10)
	require.NoError(t, err)
	require.Error(t, check())
	require.Equal(t, uint64(1), keys2.Checks())
	require.Error(t, check())
	require.Equal(t, uint64(2), keys2.Checks())
}
