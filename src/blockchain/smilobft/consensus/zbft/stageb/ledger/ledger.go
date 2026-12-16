// Package ledger is the state of stage B (docs/zbft-stage-b.md): the five operations on the notes in the reserved account, with the
// checks the chain makes, the counters and the genesis notes. It does not move coin (it says what is to be paid, and the EVM pays it)
// and it does not know the EVM: a call to it is a call of a function over a state.
//
// Every operation checks everything first and writes after: a refused operation changes nothing. (Inside the EVM a refusal also
// reverts to the snapshot of the call; the ledger does not rely on it.)
package ledger

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/params"
)

var (
	ErrNotStageB      = errors.New("ledger: the chain is not a stage B chain")
	ErrValue          = errors.New("ledger: a deposit is exactly one seat")
	ErrNoValue        = errors.New("ledger: this operation takes no coin")
	ErrFull           = errors.New("ledger: the live seats are at their most")
	ErrTooFew         = errors.New("ledger: an exit would leave fewer live seats than min-seats")
	ErrNullifier      = errors.New("ledger: the nullifier is spent")
	ErrRoot           = errors.New("ledger: the root is not one of the sealed roots of the tree")
	ErrTerm           = errors.New("ledger: the registration is for another term than the open one")
	ErrNotJudged      = errors.New("ledger: the verdict list of the term before is not out yet")
	ErrMargin         = errors.New("ledger: a note made now could not register in the open window (reg-margin)")
	ErrTurnstile      = errors.New("ledger: the notes hold less than this payment")
	ErrAddress        = errors.New("ledger: the coin cannot be paid to the reserved account")
	ErrProof          = errors.New("ledger: the proof does not verify")
	ErrInput          = errors.New("ledger: the input is not valid")
	ErrTreeCapacity   = errors.New("ledger: the note tree is full")
	errNoVerifier     = errors.New("ledger: no verifier")
	errAlreadyStarted = errors.New("ledger: the genesis notes are written once")
)

// Verifier checks the proofs of the five circuits (stageb.Keys is one; a test can plug another).
type Verifier interface {
	VerifyRegister(p *stageb.Proof, in *stageb.RegisterInputs) error
	VerifyDeposit(p *stageb.Proof, in *stageb.DepositInputs) error
	VerifyExit(p *stageb.Proof, in *stageb.ExitInputs) error
	VerifyBond(p *stageb.Proof, in *stageb.BondInputs) error
	VerifyUnshield(p *stageb.Proof, in *stageb.UnshieldInputs) error
}

// Payout is coin the reserved account owes to an address after an operation.
type Payout struct {
	To     common.Address
	Amount *big.Int
}

// Leaf is a note which an operation appended: its index in the tree and its commitment (the wallets find their notes by these logs).
type Leaf struct {
	Index  uint64
	Commit common.Hash
}

// Result is what an operation did, besides the state: what to pay and what to tell the wallets.
type Result struct {
	Payouts    []Payout
	Leaves     []Leaf
	Nullifiers []common.Hash
	Guilty     []Guilt // the keys a report marked guilty
}

// Guilt is a key which a report proved guilty, with the rate its seat will pay when it next moves.
type Guilt struct {
	Seal common.Address
	Rate uint64
}

// Ledger is the state of stage B over a state database.
type Ledger struct {
	db     staking.StateDB
	p      *staking.Params
	cfg    *params.ZBFTStageB
	v      Verifier
	domain fr.Element
	tree   *stageb.Tree
	verd   *stageb.Verdicts
	cnt    stageb.Counters
}

// New opens the ledger of a stage B chain. The verifier may be nil for a ledger which only reads or writes the genesis.
func New(db staking.StateDB, p *staking.Params, v Verifier) (*Ledger, error) {
	if p == nil || !p.StageB || p.StageBConfig == nil {
		return nil, ErrNotStageB
	}
	d, err := stageb.Domain(p.ChainID)
	if err != nil {
		return nil, err
	}
	st := stageb.NewStateStorage(db, staking.Address)
	return &Ledger{db: db, p: p, cfg: p.StageBConfig, v: v, domain: d, tree: stageb.NewTree(st), verd: stageb.NewVerdicts(st), cnt: stageb.NewCounters(st)}, nil
}

// Live is L, the live seat notes.
func (l *Ledger) Live() uint64 { return l.cnt.Live() }

// Shielded is the coin the notes may take out.
func (l *Ledger) Shielded() *big.Int { return l.cnt.Shielded() }

// Notes is the number of notes in the tree.
func (l *Ledger) Notes() uint64 { return l.tree.Count() }

// SealRoots puts the root of the tree into the ring when the tree changed in the block: called once at the end of each block.
func (l *Ledger) SealRoots() { l.tree.Seal() }

// Root is the root of the note tree now (the one of the end of the last operation: a proof may name it once SealRoots has run).
func (l *Ledger) Root() common.Hash { r := l.tree.Root(); return common.Hash(r.Bytes()) }

// SeatFloor is the least balance of a note which registers: seat-floor-bps of a seat.
func (l *Ledger) SeatFloor() *big.Int {
	f := new(big.Int).Mul(l.p.SeatSize, new(big.Int).SetUint64(l.cfg.SeatFloorBps))
	return f.Div(f, big.NewInt(10000))
}

func (l *Ledger) element(b []byte) (fr.Element, error) {
	e, err := stageb.ElementFromBytes(b)
	if err != nil {
		return e, fmt.Errorf("%w: %v", ErrInput, err)
	}
	return e, nil
}

func (l *Ledger) verifier() (Verifier, error) {
	if l.v == nil {
		return nil, errNoVerifier
	}
	return l.v, nil
}

// closedForNewNotes is the reg-margin rule: a deposit or a bond is refused in the blocks in which the note it makes could not register
// in the window of the next term with the proof it was made with (the proof of a note names the root of a block, and a note made in the
// last blocks of the window has none to register with).
func (l *Ledger) closedForNewNotes(height uint64) bool {
	next := l.p.TermStart(l.p.TermOf(height) + 1)
	return height+l.p.TermFreeze+l.cfg.RegMargin >= next
}

// capacity checks that the tree has room for n more notes.
func (l *Ledger) capacity(n uint64) error {
	if l.tree.Count()+n > uint64(1)<<stageb.TreeDepth {
		return ErrTreeCapacity
	}
	return nil
}

func hash(e fr.Element) common.Hash { return common.Hash(e.Bytes()) }

// pays takes the fee out of the notes and says to whom it goes.
func (l *Ledger) fee(res *Result, relayer common.Address) error {
	fee := l.cfg.RelayFee
	if fee.Sign() == 0 {
		return nil
	}
	if err := l.cnt.SubShielded(fee); err != nil {
		return fmt.Errorf("%w: the fee", ErrTurnstile)
	}
	res.Payouts = append(res.Payouts, Payout{To: relayer, Amount: new(big.Int).Set(fee)})
	return nil
}

func (l *Ledger) appendNote(res *Result, commit fr.Element) error {
	idx, _, err := l.tree.Append(commit)
	if err != nil {
		return ErrTreeCapacity
	}
	res.Leaves = append(res.Leaves, Leaf{Index: idx, Commit: hash(commit)})
	return nil
}

func (l *Ledger) spend(res *Result, nf fr.Element) error {
	if err := l.tree.Spend(nf); err != nil {
		return ErrNullifier
	}
	res.Nullifiers = append(res.Nullifiers, hash(nf))
	return nil
}
