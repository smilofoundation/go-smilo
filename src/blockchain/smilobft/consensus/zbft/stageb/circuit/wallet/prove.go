package wallet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn "github.com/consensys/gnark/backend/groth16/bn254"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"

	circuit "go-smilo-stageb-circuit"
)

// The operation bytes of the anonymous operations (the node's ledger and vm use the same numbers).
const (
	OpDeposit  = 0x10
	OpRegister = 0x11
	OpExit     = 0x12
	OpBond     = 0x13
	OpUnshield = 0x14
)

// ProofSize is the size of a proof in the calldata: A (G1, 64), B (G2, 128), C (G1, 64), in the raw encoding of the precompiles.
const ProofSize = 256

// Prover holds the circuits (compiled from the sources of this module, the same way the ceremony did) and the proving keys of the
// ceremony, <dir>/<name>.pk.
type Prover struct {
	c map[string]*loaded
}

type loaded struct {
	ccs constraint.ConstraintSystem
	pk  groth16.ProvingKey
}

// NewProver compiles the named circuits and reads their proving keys from dir. A key which does not belong to the circuit makes the
// proof fail (the library refuses it) or not verify at the node: check the manifest of the ceremony first.
func NewProver(dir string, names ...string) (*Prover, error) {
	p := &Prover{c: map[string]*loaded{}}
	for _, name := range names {
		var spec *circuit.Spec
		for i := range circuit.Specs {
			if circuit.Specs[i].Name == name {
				spec = &circuit.Specs[i]
			}
		}
		if spec == nil {
			return nil, fmt.Errorf("wallet: no circuit named %q", name)
		}
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, spec.New())
		if err != nil {
			return nil, fmt.Errorf("wallet: compile %s: %w", name, err)
		}
		pk := groth16.NewProvingKey(ecc.BN254)
		f, err := os.Open(filepath.Join(dir, name+".pk"))
		if err != nil {
			return nil, err
		}
		_, err = pk.ReadFrom(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("wallet: read the key of %s: %w", name, err)
		}
		p.c[name] = &loaded{ccs: ccs, pk: pk}
	}
	return p, nil
}

// WithKeys makes a prover from keys which are in memory (the tests).
func WithKeys(name string, ccs constraint.ConstraintSystem, pk groth16.ProvingKey) *Prover {
	return (&Prover{c: map[string]*loaded{}}).With(name, ccs, pk)
}

// With adds a circuit.
func (p *Prover) With(name string, ccs constraint.ConstraintSystem, pk groth16.ProvingKey) *Prover {
	if p.c == nil {
		p.c = map[string]*loaded{}
	}
	p.c[name] = &loaded{ccs: ccs, pk: pk}
	return p
}

// prove runs the prover on a full assignment; a witness which does not satisfy the circuit is an error here (and not a proof the node refuses).
func (p *Prover) prove(name string, asg frontend.Circuit) ([]byte, error) {
	l := p.c[name]
	if l == nil {
		return nil, fmt.Errorf("wallet: the prover has no key for %q", name)
	}
	// the library panics (in a goroutine of its own, which nothing can recover) on a key which is not the circuit's: look first
	if err := compatible(l.ccs, l.pk); err != nil {
		return nil, fmt.Errorf("wallet: the key for %q: %w", name, err)
	}
	w, err := frontend.NewWitness(asg, ecc.BN254.ScalarField())
	if err != nil {
		return nil, err
	}
	pr, err := groth16.Prove(l.ccs, l.pk, w)
	if err != nil {
		return nil, fmt.Errorf("wallet: the %s witness is refused by the circuit: %w", name, err)
	}
	bp, ok := pr.(*groth16bn.Proof)
	if !ok {
		return nil, fmt.Errorf("wallet: unexpected proof type %T", pr)
	}
	a, b, c := bp.Ar.RawBytes(), bp.Bs.RawBytes(), bp.Krs.RawBytes()
	out := append(append(append([]byte{}, a[:]...), b[:]...), c[:]...)
	if len(out) != ProofSize {
		return nil, errors.New("wallet: a proof is not 256 bytes")
	}
	return out, nil
}

// compatible checks that a proving key has the shape of the constraint system: the number of wires and the size of the domain.
func compatible(ccs constraint.ConstraintSystem, pk groth16.ProvingKey) error {
	k, ok := pk.(*groth16bn.ProvingKey)
	if !ok {
		return fmt.Errorf("unexpected key type %T", pk)
	}
	wires := ccs.GetNbPublicVariables() + ccs.GetNbSecretVariables() + ccs.GetNbInternalVariables()
	if len(k.InfinityA) != wires {
		return fmt.Errorf("the key has %d wires, the circuit %d: it is the key of another circuit", len(k.InfinityA), wires)
	}
	n := uint64(1)
	for n < uint64(ccs.GetNbConstraints()) {
		n <<= 1
	}
	if k.Domain.Cardinality < n {
		return fmt.Errorf("the key has a domain of %d, the circuit needs %d", k.Domain.Cardinality, n)
	}
	return nil
}

// Result is what a wallet gets from an operation: the data of the transaction, the nullifier it will show and the notes it makes (to keep).
type Result struct {
	Op        byte
	Body      []byte // the calldata after the operation byte (what the ledger decodes)
	Nullifier string // hex; empty for a deposit
	Seat      *Seat  // the new seat note, if there is one
	Value     *Value // the new value note (an exit's output, or the change of a bond or an unshield)
	Proof     []byte // the proof alone
	NoteRoot  string // the root the proof names
}

// Calldata is the data of the transaction: the operation byte and the body. A registration is not complete: see Prepared.
func (r *Result) Calldata() []byte { return append([]byte{r.Op}, r.Body...) }

// Prepared is a registration without the proofs of the key (which only the holder of the term key makes: cmd/smiloutils zbftstageb
// register-calldata). The JSON is that of the node's tool.
type Prepared struct {
	Nullifier string `json:"nullifier"`
	NewCommit string `json:"newCommit"`
	Term      uint64 `json:"term"`
	NoteRoot  string `json:"noteRoot"`
	Relayer   string `json:"relayer"`
	Proof     string `json:"proof"`
}

func hex32(e fr.Element) []byte { b := e.Bytes(); return b[:] }

func u64(v uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], v); return b[:] }

// notePath is the path of the commit in the tree of the first `count` leaves (0 = all) and the root it leads to; the commit must be one
// of those leaves.
func (v *chainView) notePath(commit fr.Element, count uint64) (root fr.Element, path, idx [circuit.DepthNote]frontend.Variable, err error) {
	if count == 0 {
		count = v.tree.Count()
	}
	if count > v.tree.Count() {
		return root, path, idx, fmt.Errorf("wallet: the root at %d leaves is asked, the chain data has %d", count, v.tree.Count())
	}
	i, ok := v.tree.Find(commit, count)
	if !ok {
		return root, path, idx, fmt.Errorf("wallet: the note %s is not among the first %d leaves of the tree", Hex(commit), count)
	}
	sib, bits, err := v.tree.PathAt(i, count)
	if err != nil {
		return root, path, idx, err
	}
	for k := range sib {
		path[k], idx[k] = bigOf(sib[k]), bits[k]
	}
	return v.tree.RootAt(count), path, idx, nil
}

func addrBig(a [20]byte) *big.Int { return new(big.Int).SetBytes(a[:]) }

// ProveDeposit proves a deposit of a seat for a note that the caller made: nk is its secret. origin is the sender of the transaction,
// nonce the nonce IN the transaction and index the number of deposits before this one in the transaction. The seat is made from
// the chain's seat size and term: the node fills the same.
func (p *Prover) ProveDeposit(c *Chain, nk fr.Element, origin [20]byte, nonce, index uint64) (*Result, error) {
	v, err := c.view()
	if err != nil {
		return nil, err
	}
	if v.seatSize.BitLen() > MaxBalanceBits || c.Term >= 1<<16 {
		return nil, errors.New("wallet: the seat size or the term is out of range")
	}
	rho := DepositRho(origin, nonce, index)
	seat := &Seat{Nk: Hex(nk), Rho: Hex(rho), Bal: v.seatSize.String(), Born: c.Term}
	commit, err := seat.Commit()
	if err != nil {
		return nil, err
	}
	asg := &circuit.DepositCircuit{Commit: bigOf(commit), Rho: bigOf(rho), SeatSize: new(big.Int).Set(v.seatSize), Born: c.Term, Nk: bigOf(nk)}
	proof, err := p.prove("deposit", asg)
	if err != nil {
		return nil, err
	}
	return &Result{Op: OpDeposit, Body: append(hex32(commit), proof...), Seat: seat, Proof: proof}, nil
}

// ProveExit proves the exit of a seat note into a value note, at the root of the first `count` leaves (0 = the newest). Every key of the
// note must be judged, and the seat must be older than the judged list of its birth.
func (p *Prover) ProveExit(c *Chain, seat *Seat, relayer [20]byte, count uint64) (*Result, error) {
	v, err := c.view()
	if err != nil {
		return nil, err
	}
	sp, err := seat.parts()
	if err != nil {
		return nil, err
	}
	commit := seatCommit(sp.owner, sp.rho, sp.bal, seat.Born, sp.kh, seat.T)
	root, npath, nidx, err := v.notePath(commit, count)
	if err != nil {
		return nil, err
	}
	slots, bal, err := v.seatSlots(c, sp, seat)
	if err != nil {
		return nil, err
	}
	for i := 0; i < 2; i++ {
		if !sp.kh[i].IsZero() && !slots[i].judged {
			return nil, fmt.Errorf("wallet: the key of the slot %d (term %d) has no verdict yet: it cannot exit", i, seat.T[i])
		}
	}
	if seat.Born+1 > c.JudgedCount {
		return nil, fmt.Errorf("wallet: the seat was born in the term %d: its verdict list is not out yet (judged %d)", seat.Born, c.JudgedCount)
	}
	if v.fee.Cmp(bal) > 0 {
		return nil, errors.New("wallet: the seat cannot pay the fee")
	}
	nf := circuit.Hash(fe(circuit.DomNullif), sp.nk, sp.rho, v.domain)
	acc, _ := ParseElem(c.VerdictAcc)
	out := &Value{Nk: seat.Nk, Rho: Hex(circuit.Hash(fe(circuit.DomRho), nf, fe(0))), Value: new(big.Int).Sub(bal, v.fee).String()}
	newCommit, err := out.Commit()
	if err != nil {
		return nil, err
	}
	asg := &circuit.ExitCircuit{Nullifier: bigOf(nf), NewCommit: bigOf(newCommit), NoteRoot: bigOf(root), VerdictAcc: bigOf(acc),
		JudgedCount: c.JudgedCount, Domain: bigOf(v.domain), Fee: new(big.Int).Set(v.fee), Relayer: addrBig(relayer),
		Nk: bigOf(sp.nk), Rho: bigOf(sp.rho), Bal: new(big.Int).Set(sp.bal), Born: seat.Born, NotePath: npath, NoteIdx: nidx}
	fillSlots(&asg.Kh, &asg.T, &asg.VerdictRoot, &asg.Reward, &asg.Rate, &asg.AccPath, &asg.VrPath, &asg.VrIdx, sp, seat, slots)
	proof, err := p.prove("exit", asg)
	if err != nil {
		return nil, err
	}
	body := append(append(append(hex32(nf), hex32(newCommit)...), hex32(root)...), proof...)
	return &Result{Op: OpExit, Body: body, Nullifier: Hex(nf), Value: out, Proof: proof, NoteRoot: Hex(root)}, nil
}

// NewKey is the term key a registration carries: its hash (h(5, seal, bls): from key.json of the node's tool) and the term.
type NewKey struct {
	KeyHash fr.Element
	Term    uint64
}

// ProveRegister proves a registration of a new term key by a seat note: the verdicts of its judged keys are applied, the unjudged key is
// carried, the fee is paid to the relayer. The result is a Prepared: the node's tool adds the proofs of the key.
func (p *Prover) ProveRegister(c *Chain, seat *Seat, key NewKey, relayer [20]byte, count uint64) (*Result, *Prepared, error) {
	v, err := c.view()
	if err != nil {
		return nil, nil, err
	}
	sp, err := seat.parts()
	if err != nil {
		return nil, nil, err
	}
	if key.KeyHash.IsZero() {
		return nil, nil, errors.New("wallet: the new key hash is zero")
	}
	commit := seatCommit(sp.owner, sp.rho, sp.bal, seat.Born, sp.kh, seat.T)
	root, npath, nidx, err := v.notePath(commit, count)
	if err != nil {
		return nil, nil, err
	}
	slots, bal, err := v.seatSlots(c, sp, seat)
	if err != nil {
		return nil, nil, err
	}
	un := [2]bool{}
	for i := 0; i < 2; i++ {
		un[i] = !sp.kh[i].IsZero() && !slots[i].judged
	}
	if un[0] && un[1] {
		return nil, nil, errors.New("wallet: two keys of the note have no verdict yet: it cannot register")
	}
	var carryKh fr.Element
	var carryT uint64
	for i := 0; i < 2; i++ {
		if un[i] {
			carryKh, carryT = sp.kh[i], seat.T[i]
		}
	}
	for i := 0; i < 2; i++ {
		if !sp.kh[i].IsZero() && key.KeyHash.Equal(&sp.kh[i]) {
			// the chain takes a seal address and a BLS key once (staking.ErrSealUsed, ErrKeyUsed): a key the note has had is used
			return nil, nil, errors.New("wallet: the new key is a key the note carries or has carried (a key is used once: make a new one for each term)")
		}
	}
	if seat.T[0]+1 > key.Term || seat.T[1]+1 > key.Term {
		return nil, nil, fmt.Errorf("wallet: the new term %d is not after the terms of the keys of the note", key.Term)
	}
	floor, fee := v.floor, v.fee
	if fee.Cmp(bal) > 0 {
		return nil, nil, errors.New("wallet: the seat cannot pay the fee")
	}
	newBal := new(big.Int).Sub(bal, fee)
	if newBal.Cmp(floor) < 0 {
		return nil, nil, fmt.Errorf("wallet: the balance after the verdicts and the fee (%s) is under the seat floor (%s)", newBal, floor)
	}
	nf := circuit.Hash(fe(circuit.DomNullif), sp.nk, sp.rho, v.domain)
	acc, _ := ParseElem(c.VerdictAcc)
	out := &Seat{Nk: seat.Nk, Rho: Hex(circuit.Hash(fe(circuit.DomRho), nf, fe(0))), Bal: newBal.String(), Born: seat.Born,
		Kh: [2]string{Hex(carryKh), Hex(key.KeyHash)}, T: [2]uint64{carryT, key.Term}}
	newCommit, err := out.Commit()
	if err != nil {
		return nil, nil, err
	}
	asg := &circuit.RegCircuit{Nullifier: bigOf(nf), NewCommit: bigOf(newCommit), NewKeyHash: bigOf(key.KeyHash), NewTerm: key.Term,
		NoteRoot: bigOf(root), VerdictAcc: bigOf(acc), JudgedCount: c.JudgedCount, Domain: bigOf(v.domain), SeatFloor: new(big.Int).Set(floor),
		Fee: new(big.Int).Set(fee), Relayer: addrBig(relayer), Nk: bigOf(sp.nk), Rho: bigOf(sp.rho), Bal: new(big.Int).Set(sp.bal), Born: seat.Born,
		NotePath: npath, NoteIdx: nidx}
	fillSlots(&asg.Kh, &asg.T, &asg.VerdictRoot, &asg.Reward, &asg.Rate, &asg.AccPath, &asg.VrPath, &asg.VrIdx, sp, seat, slots)
	proof, err := p.prove("register", asg)
	if err != nil {
		return nil, nil, err
	}
	prep := &Prepared{Nullifier: Hex(nf), NewCommit: Hex(newCommit), Term: key.Term, NoteRoot: Hex(root), Relayer: fmt.Sprintf("0x%x", relayer), Proof: "0x" + fmt.Sprintf("%x", proof)}
	return &Result{Op: OpRegister, Nullifier: Hex(nf), Seat: out, Proof: proof, NoteRoot: Hex(root)}, prep, nil
}

// ProveBond proves the bond of a value note into a seat of the chain's seat size (born in the term of the next block) and a change
// note. The value must be at least the seat size and the fee.
func (p *Prover) ProveBond(c *Chain, note *Value, relayer [20]byte, count uint64) (*Result, error) {
	v, err := c.view()
	if err != nil {
		return nil, err
	}
	vp, err := note.parts()
	if err != nil {
		return nil, err
	}
	root, npath, nidx, err := v.notePath(valueCommit(vp.owner, vp.rho, vp.value), count)
	if err != nil {
		return nil, err
	}
	change := new(big.Int).Sub(vp.value, new(big.Int).Add(v.seatSize, v.fee))
	if change.Sign() < 0 {
		return nil, errors.New("wallet: the value is under the seat size and the fee")
	}
	nf := circuit.Hash(fe(circuit.DomNullif), vp.nk, vp.rho, v.domain)
	seat := &Seat{Nk: note.Nk, Rho: Hex(circuit.Hash(fe(circuit.DomRho), nf, fe(0))), Bal: v.seatSize.String(), Born: c.Term}
	chg := &Value{Nk: note.Nk, Rho: Hex(circuit.Hash(fe(circuit.DomRho), nf, fe(1))), Value: change.String()}
	seatC, err := seat.Commit()
	if err != nil {
		return nil, err
	}
	chgC, err := chg.Commit()
	if err != nil {
		return nil, err
	}
	asg := &circuit.BondCircuit{Nullifier: bigOf(nf), NewSeat: bigOf(seatC), NewChange: bigOf(chgC), NoteRoot: bigOf(root), Domain: bigOf(v.domain),
		Fee: new(big.Int).Set(v.fee), Relayer: addrBig(relayer), Term: c.Term, SeatSize: new(big.Int).Set(v.seatSize), Nk: bigOf(vp.nk), Rho: bigOf(vp.rho),
		Value: new(big.Int).Set(vp.value), Change: change, NotePath: npath, NoteIdx: nidx}
	proof, err := p.prove("bond", asg)
	if err != nil {
		return nil, err
	}
	body := append(append(append(append(hex32(nf), hex32(seatC)...), hex32(chgC)...), hex32(root)...), proof...)
	return &Result{Op: OpBond, Body: body, Nullifier: Hex(nf), Seat: seat, Value: chg, Proof: proof, NoteRoot: Hex(root)}, nil
}

// ProveUnshield proves the spending of a value note into a public payment of amount to address and a change note.
func (p *Prover) ProveUnshield(c *Chain, note *Value, amount *big.Int, address, relayer [20]byte, count uint64) (*Result, error) {
	v, err := c.view()
	if err != nil {
		return nil, err
	}
	vp, err := note.parts()
	if err != nil {
		return nil, err
	}
	if amount == nil || amount.Sign() < 0 || amount.BitLen() > MaxBalanceBits {
		return nil, errors.New("wallet: the amount is not below 2^96")
	}
	root, npath, nidx, err := v.notePath(valueCommit(vp.owner, vp.rho, vp.value), count)
	if err != nil {
		return nil, err
	}
	change := new(big.Int).Sub(vp.value, new(big.Int).Add(amount, v.fee))
	if change.Sign() < 0 {
		return nil, errors.New("wallet: the value is under the amount and the fee")
	}
	nf := circuit.Hash(fe(circuit.DomNullif), vp.nk, vp.rho, v.domain)
	chg := &Value{Nk: note.Nk, Rho: Hex(circuit.Hash(fe(circuit.DomRho), nf, fe(0))), Value: change.String()}
	chgC, err := chg.Commit()
	if err != nil {
		return nil, err
	}
	asg := &circuit.UnshieldCircuit{Nullifier: bigOf(nf), NewChange: bigOf(chgC), NoteRoot: bigOf(root), Domain: bigOf(v.domain), Amount: new(big.Int).Set(amount),
		Address: addrBig(address), Fee: new(big.Int).Set(v.fee), Relayer: addrBig(relayer), Nk: bigOf(vp.nk), Rho: bigOf(vp.rho), Value: new(big.Int).Set(vp.value),
		Change: change, NotePath: npath, NoteIdx: nidx}
	proof, err := p.prove("unshield", asg)
	if err != nil {
		return nil, err
	}
	var amt [32]byte
	amount.FillBytes(amt[:])
	body := append(append(append(append(append(hex32(nf), hex32(chgC)...), hex32(root)...), amt[:]...), address[:]...), proof...)
	return &Result{Op: OpUnshield, Body: body, Nullifier: Hex(nf), Value: chg, Proof: proof, NoteRoot: Hex(root)}, nil
}

func fe(n uint64) fr.Element { return elemOf(n) }

// seatSlots reads the verdicts of the two slots of a seat and applies them to its balance.
func (v *chainView) seatSlots(c *Chain, sp *seatParts, seat *Seat) ([2]*slotData, *big.Int, error) {
	var slots [2]*slotData
	for i := 0; i < 2; i++ {
		d, err := v.slot(c, sp.kh[i], seat.T[i])
		if err != nil {
			return slots, nil, err
		}
		slots[i] = d
	}
	bal, _, err := applyVerdicts(sp.bal, sp.kh, seat.T, slots)
	return slots, bal, err
}

// fillSlots writes the witness of the two slots of a seat note into the arrays of a circuit.
func fillSlots(kh, t, vroot, reward, rate *[2]frontend.Variable, accPath *[2][circuit.DepthAcc]frontend.Variable,
	vrPath, vrIdx *[2][circuit.DepthVerdict]frontend.Variable, sp *seatParts, seat *Seat, slots [2]*slotData) {
	for i := 0; i < 2; i++ {
		kh[i], t[i] = bigOf(sp.kh[i]), seat.T[i]
		d := slots[i]
		reward[i], rate[i] = new(big.Int).Set(d.reward), d.rate
		vroot[i] = bigOf(d.root)
		for k := 0; k < circuit.DepthAcc; k++ {
			accPath[i][k] = d.accPath[k]
		}
		for k := 0; k < circuit.DepthVerdict; k++ {
			vrPath[i][k], vrIdx[i][k] = d.vrPath[k], d.vrIdx[k]
		}
	}
}
