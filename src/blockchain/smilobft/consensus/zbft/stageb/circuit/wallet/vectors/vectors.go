// Package vectors makes the scenario of the cross-implementation test of the wallet: a chain, and the five operations of a holder (a
// deposit, a registration, an exit, a bond and an unshield) as the wallet builds them, with real proofs of keys of a single party setup.
// The node replays it through its own ledger (consensus/zbft/stageb/ledger, TestWalletScenarioIsAcceptedByTheLedger): the roots the
// wallet rebuilt from the leaves, the nullifiers, the new leaves and the proofs must be what the node computes and accepts.
//
// The keys are test keys (a single party knows the toxic waste): never for a chain.
package vectors

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"

	circuit "go-smilo-stageb-circuit"
	"go-smilo-stageb-circuit/ceremony"
	"go-smilo-stageb-circuit/wallet"
)

// Config of the chain of the scenario: the node builds the same (the numbers are in the file, the node reads them).
const (
	ChainID    = 7777
	SeatSize   = 1_000_000
	RelayFee   = 1000
	FloorBps   = 8000
	TermLength = 100
	Judged     = 2 // the terms 0 and 1 have their lists
)

// Step is one operation: the data of the transaction and what the node must see.
type Step struct {
	Name       string           `json:"name"`
	Op         int              `json:"op"`
	Body       string           `json:"body"` // hex of the calldata after the operation byte (a registration: the node's tool adds the proofs of the key: see Prepared)
	Prepared   *wallet.Prepared `json:"prepared,omitempty"`
	Relayer    string           `json:"relayer"`
	Origin     string           `json:"origin,omitempty"` // deposit: the sender
	Nonce      uint64           `json:"nonce,omitempty"`
	Index      uint64           `json:"index,omitempty"`
	Amount     string           `json:"amount,omitempty"` // unshield
	To         string           `json:"to,omitempty"`
	RootBefore string           `json:"rootBefore"` // the root of the tree before the step (the node's must be the same)
	Count      uint64           `json:"count"`      // the number of leaves before the step
	Leaves     []string         `json:"leaves"`     // the leaves the step appends, in order
	Nullifier  string           `json:"nullifier,omitempty"`
	Live       uint64           `json:"live"` // the number of live seats after the step
}

// Vector is the file.
type Vector struct {
	ChainID    uint64        `json:"chainId"`
	Domain     string        `json:"domain"`
	SeatSize   string        `json:"seatSize"`
	RelayFee   string        `json:"relayFee"`
	FloorBps   uint64        `json:"floorBps"`
	TermLength uint64        `json:"termLength"`
	Term       uint64        `json:"term"` // the term of the heights of the steps
	Keys       []string      `json:"keys"` // the verifying keys in the node's blob, in the order register, deposit, exit, bond, unshield
	KeyHash    string        `json:"newKeyHash"`
	Chain      *wallet.Chain `json:"chain"` // the data at the start (the genesis notes and the verdict lists)
	Steps      []Step        `json:"steps"`
}

func el(n uint64) fr.Element { var e fr.Element; e.SetUint64(n); return e }

func rec(kh uint64, reward string, rate uint64) wallet.Record {
	return wallet.Record{KeyHash: wallet.Hex(el(kh)), Reward: reward, Rate: rate}
}

func seatNote(nk, rho uint64, born uint64, kh0 uint64, t0 uint64) *wallet.Seat {
	s := &wallet.Seat{Nk: wallet.Hex(el(nk)), Rho: wallet.Hex(el(rho)), Bal: fmt.Sprint(SeatSize), Born: born}
	if kh0 != 0 {
		s.Kh[0], s.T[0] = wallet.Hex(el(kh0)), t0
	}
	return s
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func hexAddr(b [20]byte) string { return fmt.Sprintf("0x%x", b[:]) }

// Generate writes the scenario to path. keyFile is the key.json of the node's tool (only the key hash is read from it: the node test
// signs with the secrets of the file). It must run in the directory of the circuits (the ceremony pins the sources).
func Generate(path, keyFile string) error {
	var kf struct {
		KeyHash string `json:"keyHash"`
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &kf); err != nil {
		return err
	}
	newKh, err := wallet.ParseElem(kf.KeyHash)
	if err != nil {
		return err
	}

	// the keys of a single party setup, five circuits
	var blobs []string
	prover := &wallet.Prover{}
	for _, spec := range circuit.Specs {
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, spec.New())
		if err != nil {
			return err
		}
		pk, vk, err := groth16.Setup(ccs)
		if err != nil {
			return err
		}
		blob, err := ceremony.NodeVK(vk)
		if err != nil {
			return err
		}
		blobs = append(blobs, hex.EncodeToString(blob))
		prover.With(spec.Name, ccs, pk)
	}

	domain := circuit.Hash(el(11), el(ChainID))
	// the chain: seven genesis seat notes. The seat A (index 0) has a key of the term 0 judged with a penalty, the seat B (index 1) one
	// judged with a reward only; the others have no key.
	seatA := seatNote(11, 21, 0, 9001, 0)
	seatB := seatNote(12, 22, 0, 9002, 0)
	var notes []string
	for i, s := range []*wallet.Seat{seatA, seatB, seatNote(13, 23, 0, 0, 0), seatNote(14, 24, 0, 0, 0), seatNote(15, 25, 0, 0, 0), seatNote(16, 26, 0, 0, 0), seatNote(17, 27, 0, 0, 0)} {
		c, err := s.Commit()
		if err != nil {
			return fmt.Errorf("genesis note %d: %w", i, err)
		}
		notes = append(notes, wallet.Hex(c))
	}
	chain := &wallet.Chain{
		Domain: wallet.Hex(domain), SeatSize: fmt.Sprint(SeatSize), SeatFloor: fmt.Sprint(SeatSize * FloorBps / 10000), RelayFee: fmt.Sprint(RelayFee),
		Term: 2, RegTerm: 3, JudgedCount: Judged, Notes: notes,
		Lists: [][]wallet.Record{
			{rec(8001, "0", 0), rec(9001, "100", 500), rec(8002, "7", 1000), rec(9002, "5000", 0)}, // the term 0
			{rec(8003, "0", 0)}, // the term 1
		},
	}
	// the accumulator the lists make
	v, err := chain.Check()
	if err != nil {
		return err
	}
	chain.VerdictAcc = wallet.Hex(v)

	vec := &Vector{ChainID: ChainID, Domain: wallet.Hex(domain), SeatSize: chain.SeatSize, RelayFee: chain.RelayFee, FloorBps: FloorBps,
		TermLength: TermLength, Term: chain.Term, Keys: blobs, KeyHash: kf.KeyHash, Chain: clone(chain)}

	relayer := [20]byte{0xab, 0xc0}
	live := uint64(7)
	step := func(name string, op byte, res *wallet.Result, leaves []string) *Step {
		count, root := uint64(len(chain.Notes)), mustRoot(chain)
		s := Step{Name: name, Op: int(op), Relayer: hexAddr(relayer), RootBefore: root, Count: count, Leaves: leaves}
		if res != nil {
			s.Body, s.Nullifier = hex.EncodeToString(res.Body), res.Nullifier
		}
		return &s
	}
	push := func(s *Step, leaves ...string) {
		chain.Notes = append(chain.Notes, leaves...)
		vec.Steps = append(vec.Steps, *s)
	}
	commitOf := func(c interface{ Commit() (fr.Element, error) }) string {
		e, err := c.Commit()
		must(err)
		return wallet.Hex(e)
	}

	// 1. a deposit by an account: a new seat note
	origin := [20]byte{0xde, 0xad}
	nkD := el(31)
	rd, err := prover.ProveDeposit(chain, nkD, origin, 5, 0)
	if err != nil {
		return err
	}
	live++
	s := step("deposit", wallet.OpDeposit, rd, []string{commitOf(rd.Seat)})
	s.Origin, s.Nonce, s.Index, s.Live = hexAddr(origin), 5, 0, live
	push(s, s.Leaves...)

	// 2. the registration of the seat A for the term 3
	rr, prep, err := prover.ProveRegister(chain, seatA, wallet.NewKey{KeyHash: newKh, Term: chain.RegTerm}, relayer, 0)
	if err != nil {
		return err
	}
	s = step("register", wallet.OpRegister, rr, []string{commitOf(rr.Seat)})
	s.Prepared, s.Live = prep, live
	push(s, s.Leaves...)

	// 3. the exit of the seat B: a value note
	re, err := prover.ProveExit(chain, seatB, relayer, 0)
	if err != nil {
		return err
	}
	live--
	s = step("exit", wallet.OpExit, re, []string{commitOf(re.Value)})
	s.Live = live
	push(s, s.Leaves...)

	// 4. the bond of the value note: a seat note and a change note
	rb, err := prover.ProveBond(chain, re.Value, relayer, 0)
	if err != nil {
		return err
	}
	live++
	s = step("bond", wallet.OpBond, rb, []string{commitOf(rb.Seat), commitOf(rb.Value)})
	s.Live = live
	push(s, s.Leaves...)

	// 5. the unshield of part of the change note
	to := [20]byte{0xbe, 0xef, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18}
	ru, err := prover.ProveUnshield(chain, rb.Value, big.NewInt(1000), to, relayer, 0)
	if err != nil {
		return err
	}
	s = step("unshield", wallet.OpUnshield, ru, []string{commitOf(ru.Value)})
	s.Amount, s.To, s.Live = "1000", hexAddr(to), live
	push(s, s.Leaves...)

	out, err := json.MarshalIndent(vec, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

func clone(c *wallet.Chain) *wallet.Chain {
	b, _ := json.Marshal(c)
	var o wallet.Chain
	must(json.Unmarshal(b, &o))
	return &o
}

func mustRoot(c *wallet.Chain) string {
	r, err := c.NoteRoot()
	must(err)
	return wallet.Hex(r)
}
