package ledger

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

// DepositArgs are the fields of a deposit: the commitment of the note and the proof. The node fills the rest.
type DepositArgs struct {
	Commit common.Hash
	Proof  *stageb.Proof
}

// Deposit takes one seat of coin (value, moved by the EVM) into a note. origin and nonce are those of the transaction, index counts the
// deposits of the transaction (stageb.DepositRho).
func (l *Ledger) Deposit(a *DepositArgs, value *big.Int, origin common.Address, nonce, index, height uint64) (*Result, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	if value == nil || value.Cmp(l.p.SeatSize) != 0 {
		return nil, ErrValue
	}
	if l.closedForNewNotes(height) {
		return nil, ErrMargin
	}
	if l.cnt.Live() >= stageb.MaxKeys {
		return nil, ErrFull
	}
	if err := l.capacity(1); err != nil {
		return nil, err
	}
	commit, err := l.element(a.Commit[:])
	if err != nil {
		return nil, err
	}
	in := &stageb.DepositInputs{Commit: commit, Rho: stageb.DepositRho(origin, nonce, index), SeatSize: new(big.Int).Set(l.p.SeatSize), Born: l.p.TermOf(height)}
	if err := v.VerifyDeposit(a.Proof, in); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	var res Result
	if err := l.cnt.AddShielded(value); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, commit); err != nil {
		return nil, err
	}
	l.cnt.SetLive(l.cnt.Live() + 1)
	return &res, nil
}

// RegisterArgs are the fields of a registration: what the holder names. The relayer is the caller, and the node fills the rest.
type RegisterArgs struct {
	Nullifier common.Hash
	NewCommit common.Hash
	Term      uint64
	NoteRoot  common.Hash
	Key       staking.AnonKey
	Proof     *stageb.Proof
}

// Register spends a note and names the key of a new term (docs/zbft-stage-b.md, Register). relayer is the caller of the operation.
func (l *Ledger) Register(a *RegisterArgs, relayer common.Address, height uint64) (*Result, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	if err := staking.RegistrationWindow(l.db, l.p, a.Term, height); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTerm, err)
	}
	if l.verd.JudgedCount()+1 < a.Term {
		return nil, ErrNotJudged
	}
	nf, err := l.element(a.Nullifier[:])
	if err != nil {
		return nil, err
	}
	newCommit, err := l.element(a.NewCommit[:])
	if err != nil {
		return nil, err
	}
	root, err := l.element(a.NoteRoot[:])
	if err != nil {
		return nil, err
	}
	if l.tree.Spent(nf) {
		return nil, ErrNullifier
	}
	if !l.tree.IsKnownRoot(root) {
		return nil, ErrRoot
	}
	if err := l.capacity(1); err != nil {
		return nil, err
	}
	if l.cnt.Shielded().Cmp(l.cfg.RelayFee) < 0 {
		return nil, fmt.Errorf("%w: the fee", ErrTurnstile)
	}
	kh, err := stageb.KeyHash(a.Key.Seal, a.Key.BLS)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInput, err)
	}
	in := &stageb.RegisterInputs{Nullifier: nf, NewCommit: newCommit, NewKeyHash: kh, NewTerm: a.Term, NoteRoot: root, VerdictAcc: l.verd.Acc(),
		JudgedCount: l.verd.JudgedCount(), Domain: l.domain, SeatFloor: l.SeatFloor(), Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
	if err := v.VerifyRegister(a.Proof, in); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	// the proofs of possession of the key (they check the key was not registered before) are the last check: nothing is written before
	if err := staking.RegisterAnonKey(l.db, l.p, a.Term, a.Nullifier, a.NewCommit, relayer, a.Key); err != nil {
		return nil, err
	}
	var res Result
	if err := l.spend(&res, nf); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, newCommit); err != nil {
		return nil, err
	}
	if err := l.fee(&res, relayer); err != nil {
		return nil, err
	}
	return &res, nil
}

// ExitArgs are the fields of an exit.
type ExitArgs struct {
	Nullifier common.Hash
	NewCommit common.Hash // the value note
	NoteRoot  common.Hash
	Proof     *stageb.Proof
}

// Exit spends a seat note into a value note, if the seats left are enough.
func (l *Ledger) Exit(a *ExitArgs, relayer common.Address) (*Result, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	if l.cnt.Live() <= l.cfg.MinSeatsOrDefault() {
		return nil, ErrTooFew
	}
	nf, err := l.element(a.Nullifier[:])
	if err != nil {
		return nil, err
	}
	newCommit, err := l.element(a.NewCommit[:])
	if err != nil {
		return nil, err
	}
	root, err := l.element(a.NoteRoot[:])
	if err != nil {
		return nil, err
	}
	if l.tree.Spent(nf) {
		return nil, ErrNullifier
	}
	if !l.tree.IsKnownRoot(root) {
		return nil, ErrRoot
	}
	if err := l.capacity(1); err != nil {
		return nil, err
	}
	if l.cnt.Shielded().Cmp(l.cfg.RelayFee) < 0 {
		return nil, fmt.Errorf("%w: the fee", ErrTurnstile)
	}
	in := &stageb.ExitInputs{Nullifier: nf, NewCommit: newCommit, NoteRoot: root, VerdictAcc: l.verd.Acc(), JudgedCount: l.verd.JudgedCount(),
		Domain: l.domain, Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
	if err := v.VerifyExit(a.Proof, in); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	var res Result
	if err := l.spend(&res, nf); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, newCommit); err != nil {
		return nil, err
	}
	l.cnt.SetLive(l.cnt.Live() - 1)
	if err := l.fee(&res, relayer); err != nil {
		return nil, err
	}
	return &res, nil
}

// BondArgs are the fields of a bond.
type BondArgs struct {
	Nullifier common.Hash
	NewSeat   common.Hash
	NewChange common.Hash
	NoteRoot  common.Hash
	Proof     *stageb.Proof
}

// Bond spends a value note into a seat note and a change note.
func (l *Ledger) Bond(a *BondArgs, relayer common.Address, height uint64) (*Result, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	if l.closedForNewNotes(height) {
		return nil, ErrMargin
	}
	if l.cnt.Live() >= stageb.MaxKeys {
		return nil, ErrFull
	}
	nf, err := l.element(a.Nullifier[:])
	if err != nil {
		return nil, err
	}
	newSeat, err := l.element(a.NewSeat[:])
	if err != nil {
		return nil, err
	}
	newChange, err := l.element(a.NewChange[:])
	if err != nil {
		return nil, err
	}
	root, err := l.element(a.NoteRoot[:])
	if err != nil {
		return nil, err
	}
	if l.tree.Spent(nf) {
		return nil, ErrNullifier
	}
	if !l.tree.IsKnownRoot(root) {
		return nil, ErrRoot
	}
	if err := l.capacity(2); err != nil {
		return nil, err
	}
	if l.cnt.Shielded().Cmp(l.cfg.RelayFee) < 0 {
		return nil, fmt.Errorf("%w: the fee", ErrTurnstile)
	}
	in := &stageb.BondInputs{Nullifier: nf, NewSeat: newSeat, NewChange: newChange, NoteRoot: root, Domain: l.domain, Fee: new(big.Int).Set(l.cfg.RelayFee),
		Relayer: relayer, Term: l.p.TermOf(height), SeatSize: new(big.Int).Set(l.p.SeatSize)}
	if err := v.VerifyBond(a.Proof, in); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	var res Result
	if err := l.spend(&res, nf); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, newSeat); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, newChange); err != nil {
		return nil, err
	}
	l.cnt.SetLive(l.cnt.Live() + 1)
	if err := l.fee(&res, relayer); err != nil {
		return nil, err
	}
	return &res, nil
}

// UnshieldArgs are the fields of an unshield.
type UnshieldArgs struct {
	Nullifier common.Hash
	NewChange common.Hash
	NoteRoot  common.Hash
	Amount    *big.Int
	Address   common.Address
	Proof     *stageb.Proof
}

// Unshield spends a value note, pays a public amount to a public address and keeps the change in a note. It never pays more than the
// notes took in (the turnstile).
func (l *Ledger) Unshield(a *UnshieldArgs, relayer common.Address) (*Result, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	if a.Amount == nil || a.Amount.Sign() < 0 || a.Amount.BitLen() > stageb.MaxBalanceBits {
		return nil, fmt.Errorf("%w: the amount", ErrInput)
	}
	if a.Address == staking.Address {
		return nil, ErrAddress
	}
	nf, err := l.element(a.Nullifier[:])
	if err != nil {
		return nil, err
	}
	newChange, err := l.element(a.NewChange[:])
	if err != nil {
		return nil, err
	}
	root, err := l.element(a.NoteRoot[:])
	if err != nil {
		return nil, err
	}
	if l.tree.Spent(nf) {
		return nil, ErrNullifier
	}
	if !l.tree.IsKnownRoot(root) {
		return nil, ErrRoot
	}
	if err := l.capacity(1); err != nil {
		return nil, err
	}
	total := new(big.Int).Add(a.Amount, l.cfg.RelayFee)
	if l.cnt.Shielded().Cmp(total) < 0 {
		return nil, ErrTurnstile
	}
	in := &stageb.UnshieldInputs{Nullifier: nf, NewChange: newChange, NoteRoot: root, Domain: l.domain, Amount: new(big.Int).Set(a.Amount),
		Address: a.Address, Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
	if err := v.VerifyUnshield(a.Proof, in); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	var res Result
	if err := l.spend(&res, nf); err != nil {
		return nil, err
	}
	if err := l.appendNote(&res, newChange); err != nil {
		return nil, err
	}
	if err := l.cnt.SubShielded(a.Amount); err != nil {
		return nil, ErrTurnstile
	}
	if a.Amount.Sign() > 0 {
		res.Payouts = append(res.Payouts, Payout{To: a.Address, Amount: new(big.Int).Set(a.Amount)})
	}
	if err := l.fee(&res, relayer); err != nil {
		return nil, err
	}
	return &res, nil
}

// Report is the evidence of an equivocation of a term key (the RLP of staking.Equivocation, the same as stage A): the key is marked
// guilty with its rate, which the settlement of its term writes into the verdict list, and the reporter is paid the fixed
// `report-reward` from the pool of the term of the key. The sender is the reporter. A refused report changes nothing.
func (l *Ledger) Report(reporter common.Address, evidence []byte, height uint64) (*Result, error) {
	e, err := staking.DecodeEvidence(evidence)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInput, err)
	}
	rate, paid, err := staking.ReportEquivocationB(l.db, l.p, reporter, e, height)
	if err != nil {
		return nil, err
	}
	res := &Result{Guilty: []Guilt{{Seal: e.Seal, Rate: rate}}}
	if paid.Sign() > 0 {
		res.Payouts = append(res.Payouts, Payout{To: reporter, Amount: paid})
	}
	return res, nil
}
