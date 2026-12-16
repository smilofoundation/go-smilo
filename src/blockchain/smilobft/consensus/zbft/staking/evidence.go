package staking

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// Evidence of an equivocation (issue 252): two statements which a term key signed for the same height and round and which differ
// (two votes of one code for two values, or a vote for a block and a vote for nil, or two proposals). Anybody can send it in a
// transaction to the staking account; the chain checks it with the BLS key which the registry of the term keys has for the seal
// address, with no need of the committee of that height: the key is registered for one term, and the height must be in it.
//
// The penalty is a debt of the staker of the key (consensus/zbft/staking/slash.go), once for each key (a flag): evidence of the same
// key again makes none. The staker is out of the committee for JailTerms terms. The reporter earns a share of the penalty.

var (
	ErrEvidenceRecovery = errors.New("staking: no evidence for the height of a recovery fork: the old committee and the committee of the fork signed it")
	ErrEvidenceWindow   = errors.New("staking: the evidence is too old, or is for a block which is not made yet")
	ErrEvidenceInvalid  = errors.New("staking: the evidence is not valid")
	ErrUnknownSeal      = errors.New("staking: the seal address is not a registered term key")
	ErrEvidenceTerm     = errors.New("staking: the key was not the key of the term of that height")
	ErrSameStatement    = errors.New("staking: the two statements are the same: no equivocation")
	ErrAlreadyGuilty    = errors.New("staking: the key was proved guilty before")
	ErrEvidenceSig      = errors.New("staking: a signature of the evidence does not verify")
)

// Statement is a message of the consensus which a term key signed.
type Statement struct {
	Code       uint8       // message.ProposalCode, PrevoteCode or PrecommitCode
	Height     uint64      // the height
	Round      uint64      // the round
	ValidRound uint64      // proposals only
	ValidNil   bool        // proposals only: the valid round is nil
	Value      common.Hash // the hash of the block (nil vote: the zero hash)
	VRFKey     []byte      // proposals with the lottery only
	VRFProof   []byte
	Sig        []byte // the BLS signature, 96 bytes
}

// Equivocation is the evidence: the seal address of the key and two statements.
type Equivocation struct {
	Seal common.Address
	A, B Statement
}

// MaxEvidenceSize bounds the encoded evidence.
const MaxEvidenceSize = 2048

// EncodeEvidence is the encoding of the evidence which goes in the transaction.
func EncodeEvidence(e *Equivocation) ([]byte, error) { return rlp.EncodeToBytes(e) }

// DecodeEvidence decodes it, refusing what is too big or has trailing bytes.
func DecodeEvidence(b []byte) (*Equivocation, error) {
	if len(b) > MaxEvidenceSize {
		return nil, ErrEvidenceInvalid
	}
	e := new(Equivocation)
	if err := rlp.DecodeBytes(b, e); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEvidenceInvalid, err)
	}
	return e, nil
}

// signatureInput is what the statement's signature covers, as the message of that code computes it.
func (s *Statement) signatureInput() (common.Hash, error) {
	switch s.Code {
	case message.PrevoteCode, message.PrecommitCode:
		if s.ValidRound != 0 || s.ValidNil || len(s.VRFKey) != 0 || len(s.VRFProof) != 0 {
			return common.Hash{}, ErrEvidenceInvalid
		}
		return message.VoteSignatureInput(s.Height, s.Round, s.Code, s.Value), nil
	case message.ProposalCode:
		if (len(s.VRFKey) != 0 || len(s.VRFProof) != 0) && (len(s.VRFKey) != message.VRFKeySize || len(s.VRFProof) != message.VRFProofSize) {
			return common.Hash{}, ErrEvidenceInvalid
		}
		if s.ValidNil && s.ValidRound != 0 {
			return common.Hash{}, ErrEvidenceInvalid
		}
		return message.ProposalSignatureInput(s.Round, s.Height, s.ValidRound, s.ValidNil, s.Value, s.VRFKey, s.VRFProof), nil
	}
	return common.Hash{}, ErrEvidenceInvalid
}

// SignatureInput is the hash the signature of the statement covers (the node builds statements from the messages it receives).
func (s *Statement) SignatureInput() (common.Hash, error) { return s.signatureInput() }

// CheckEvidence verifies the evidence against the registry of the term keys at a height (the height of the block which carries it):
// it returns the key it accuses. It changes nothing.
func CheckEvidence(db StateDB, p *Params, e *Equivocation, height uint64) (TermKey, error) {
	if p.TermLength == 0 {
		return TermKey{}, ErrTermLength
	}
	key, ok := SealOwner(db, e.Seal)
	if !ok {
		return TermKey{}, ErrUnknownSeal
	}
	a, b := &e.A, &e.B
	if a.Code != b.Code || a.Height != b.Height || a.Round != b.Round || a.Height == 0 {
		return TermKey{}, ErrEvidenceInvalid
	}
	// the statement is of a block which was made, not too long ago: the unbonding period holds the stake of the accused until then
	if a.Height >= height || height-a.Height > p.UnbondingPeriod {
		return TermKey{}, ErrEvidenceWindow
	}
	for _, r := range p.RecoveryBlocks {
		if a.Height == r {
			return TermKey{}, ErrEvidenceRecovery
		}
	}
	if p.TermOf(a.Height) != key.Term {
		return TermKey{}, ErrEvidenceTerm
	}
	ia, err := a.signatureInput()
	if err != nil {
		return TermKey{}, err
	}
	ib, err := b.signatureInput()
	if err != nil {
		return TermKey{}, err
	}
	if ia == ib {
		return TermKey{}, ErrSameStatement
	}
	pub, err := blst.PublicKeyFromBytes(key.BLS)
	if err != nil {
		return TermKey{}, fmt.Errorf("%w: %v", ErrBadKey, err)
	}
	for _, st := range []struct {
		s  *Statement
		in common.Hash
	}{{a, ia}, {b, ib}} {
		sig, err := blst.SignatureFromBytes(st.s.Sig)
		if err != nil || sig.IsZero() || !sig.Verify(pub, st.in[:], false) {
			return TermKey{}, ErrEvidenceSig
		}
	}
	return key, nil
}

// ReportEquivocation checks the evidence and punishes the key: the staker has the debt of the penalty (a part of its stake, see
// SlashEquivocationBps), is out of the committee for JailTerms terms, and the reporter earns its share (from the fees of the term of the key on a chain which sets the fees aside, see reportReward; else from the burned penalty). It returns the penalty.
func ReportEquivocation(db StateDB, p *Params, reporter common.Address, e *Equivocation, height uint64) (*big.Int, error) {
	key, err := CheckEvidence(db, p, e, height)
	if err != nil {
		return nil, err
	}
	if Guilty(db, e.Seal) {
		return nil, ErrAlreadyGuilty
	}
	return punish(db, p, reporter, e.Seal, key, height, p.SlashEquivocationBps), nil
}

// punish is the verdict on a key (the same for a proof of equivocation, of a fault against a rule and an accusation which was not
// answered): the key is guilty, the staker has the debt of the penalty of `base` basis points of its stake plus the correlation, is out
// of the committee for JailTerms terms, and the reporter earns its share. It returns the penalty (what the staker owes, with the extra
// the staker of each earlier key of the term owes now). The caller has checked that the key is not guilty.
func punish(db StateDB, p *Params, reporter, seal common.Address, key TermKey, height uint64, base uint64) *big.Int {
	Init(db)
	// stage A writes 1; a stage B chain writes the rate plus one (report_stageb.go): the word is read as a flag by every reader but
	// GuiltyRate, which a chain with the rules of the paper on stage B (part c) must not call for a key punished here
	db.SetState(Address, slot(kGuilty, addrHash(seal), 0), hashOfU64(1))
	// A key of a term pays for the other keys of the term which are guilty, whichever was reported first. The stake each owes a
	// fraction of is the one it had when its own key was reported (kept with it), so that what the seats burned by the other reports
	// leave is not what the later ones are charged on: for a staker with one guilty key, with N guilty keys in the term (N up to
	// maxCorrelated) it owes stake * (base + (N-1) * correlation), in any order of the reports. The key reported when `before` keys were
	// guilty pays base + before * correlation, and the staker of each earlier key is charged the correlation once more. A cartel which
	// chooses the order does not choose its price. More than maxCorrelated keys of a term cost each key reported after them as much as
	// the last one (the work of a report is bounded).
	before := GuiltyInTerm(db, key.Term)
	db.SetState(Address, slot(kGuiltyCount, common.Hash{}, key.Term), hashOfU64(before+1))
	counted := before
	if counted > maxCorrelated-1 {
		counted = maxCorrelated - 1
	}
	rate := base + counted*p.SlashCorrelationBps
	if rate > bps {
		rate = bps
	}
	stake := Stake(db, p, key.Staker)
	penalty := penaltyOf(stake, rate)
	penalty = capToRoom(penalty, stake, debtOf(db, key.Staker, debtEquivocation))
	total := new(big.Int).Set(penalty)
	jail(db, key.Staker, p.TermOf(height)+p.JailTerms)
	AddDebt(db, p, key.Staker, debtEquivocation, penalty)
	if before < maxCorrelated {
		for i := uint64(0); i < before; i++ {
			earlier := common.BytesToAddress(db.GetState(Address, slot(kGuiltyList, hashOfU64(key.Term), i)).Bytes())
			snap := new(big.Int).SetBytes(db.GetState(Address, slot(kGuiltyList, hashOfU64(key.Term), maxCorrelated+i)).Bytes())
			extra := penaltyOf(snap, p.SlashCorrelationBps)
			extra = capToRoom(extra, Stake(db, p, earlier), debtOf(db, earlier, debtEquivocation))
			AddDebt(db, p, earlier, debtEquivocation, extra)
			total.Add(total, extra)
		}
		db.SetState(Address, slot(kGuiltyList, hashOfU64(key.Term), before), common.BytesToHash(key.Staker.Bytes()))
		db.SetState(Address, slot(kGuiltyList, hashOfU64(key.Term), maxCorrelated+before), hashOfBig(stake))
	}
	if p.RewardsOn() {
		reportReward(db, p, reporter, key.Term, total)
		return total
	}
	// the reward is credited, and paid from the pool when the penalty is burned (the claim of the reporter pays as much as the pool has)
	reward := poolPart(p, debtEquivocation, total)
	if reward.Sign() > 0 {
		db.SetState(Address, slot(kCredit, addrHash(reporter), 0), hashOfBig(new(big.Int).Add(Credit(db, reporter), reward)))
		addCounter(db, cCredit, reward)
	}
	return total
}

// GuiltyInTerm is the number of keys of the term which were proved guilty.
func GuiltyInTerm(db StateDB, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kGuiltyCount, common.Hash{}, term)))
}

// EvidenceFor builds the evidence of two signed messages of a key (for the detector and the tools).
func EvidenceFor(seal common.Address, a, b Statement) *Equivocation {
	if bytes.Compare(a.Value[:], b.Value[:]) > 0 { // a canonical order, the same evidence whoever builds it
		a, b = b, a
	}
	return &Equivocation{Seal: seal, A: a, B: b}
}

// capToRoom limits an amount to what is left of the stake after the debt the staker has already (never below zero).
func capToRoom(amount, stake, debt *big.Int) *big.Int {
	room := new(big.Int).Sub(stake, debt)
	if room.Sign() < 0 {
		room.SetInt64(0)
	}
	if amount.Cmp(room) > 0 {
		return room
	}
	return amount
}
