package staking

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
)

// The rules of the paper on a stage B chain (docs/zbft-stage-b.md, "Verdicts"): the three kinds of proof of stage A (faults.go), operation
// 0x16, with the differences a key without a staker needs:
//
//   - any account may send one. A misbehaviour proof and an innocence proof carry no coin. An accusation carries exactly `report-bond`.
//   - the verdict is the one of an equivocation (a rate in the verdict list of the term of the key, markGuiltyB), with the base
//     `slash-rule-bps`: there is no debt, no jail and no stake to take it from. The seat which holds the key pays it when it moves.
//   - the reporter of a misbehaviour proof is paid `report-reward` from the pool of the term of the key, as the reporter of an equivocation.
//   - the bond of an accusation is returned with the reward when the accused does not answer in its window; it goes to the pool of the term
//     of the accused when the accused answers (the accuser loses it: an accusation which fails costs something, and the keys of the term, the
//     accused among them, share it). The coin is counted in cBonds while it waits.
//
// The cheap state checks run before the signatures are verified: the sender is no staker, so a report which is going to be refused must not
// cost the nodes a pairing for each of its signatures.

var (
	// ErrBondValue is a call whose value is not what its kind of proof takes: the bond for an accusation, nothing for the others.
	// ErrFaultGas is a report whose gas runs out when its proof is to be checked (the state checks came first and were paid).
	ErrFaultGas  = errors.New("staking: the gas of the report does not cover the check of its proof")
	ErrBondValue = errors.New("staking: the value of the report is the bond of an accusation, and nothing for a proof of misbehaviour or of innocence")
)

// Payout is coin which the end of a block moves from the staking account to an address (a stage B accusation which was not answered: the
// bond comes back with the reward of the accuser). The account is never left with less than its counters hold: the caller moves no more
// than the account has.
type Payout struct {
	To     common.Address
	Amount *big.Int
}

// FaultGasChecks is the part of the gas of a report (staking.FaultGas) which pays for the decoding and the state checks: a report which one
// of them refuses (a key guilty, an accusation open, a window, the queue) costs its sender this and not the check of the proof.
const FaultGasChecks = 200_000

// proofGas takes the rest of the gas of the report (FaultGas less FaultGasChecks) before the committee is built and the signatures are
// verified. spend takes the gas and says whether there was enough; nil (a test) takes none.
func proofGas(spend func(uint64) bool, r *FaultReport) error {
	if spend != nil && !spend(FaultGas(r)-FaultGasChecks) {
		return ErrFaultGas
	}
	return nil
}

// ReportBond is the bond of an accusation on a stage B chain (0 when the chain has none).
func (p *Params) ReportBond() *big.Int {
	if p.StageBConfig == nil || p.StageBConfig.ReportBond == nil {
		return new(big.Int)
	}
	return p.StageBConfig.ReportBond
}

// FaultResultB is what an operation 0x16 did: what the reporter is paid from the pool (the caller moves the coin; the counters here are
// settled), and the verdict if the proof was one (a proof of misbehaviour).
type FaultResultB struct {
	Reward *big.Int
	Guilty bool
	Seal   common.Address
	Rate   uint64
}

// ReportFaultB handles an operation 0x16: a proof of a fault, an accusation, or an innocence proof, on a stage B chain. value is the coin the
// call carries (already in the account). spend takes the gas of the check of the proof, after the state checks (see proofGas).
func ReportFaultB(db StateDB, p *Params, reporter common.Address, value *big.Int, r *FaultReport, height uint64, getHash func(uint64) common.Hash, spend func(uint64) bool) (*FaultResultB, error) {
	if !p.StageB || p.StageBConfig == nil {
		return nil, ErrNoStageB
	}
	if !p.FaultsOn() {
		return nil, ErrRulesOff
	}
	proof, epoch, err := faultHead(p, r, height)
	if err != nil {
		return nil, err
	}
	seal, key, err := faultOffender(db, p, r, proof, epoch)
	if err != nil {
		return nil, err
	}
	h := proof.Message.H()
	bond := p.ReportBond()
	switch proof.Type {
	case rules.Misbehaviour:
		if value.Sign() != 0 {
			return nil, ErrBondValue
		}
		if height > p.EvidenceEnd(key.Term) || height-h > p.AccountabilityRange {
			return nil, ErrFaultWindow
		}
		if Guilty(db, seal) {
			return nil, ErrAlreadyGuilty
		}
		if err := proofGas(spend, r); err != nil {
			return nil, err
		}
		t, err := finishFault(db, p, r, proof, epoch, seal, key)
		if err != nil {
			return nil, err
		}
		if !rules.VerifyMisbehaviour(proof, t.committee) {
			return nil, ErrFaultInvalid
		}
		rate := markGuiltyB(db, p, seal, key.Term, p.SlashRuleBps)
		return &FaultResultB{Reward: payReportRewardB(db, p, key.Term), Guilty: true, Seal: seal, Rate: rate}, nil
	case rules.Accusation:
		if value.Cmp(bond) != 0 {
			return nil, ErrBondValue
		}
		if err := rules.PreVerifyAccusation(h, height, p.AccountabilityRange, p.AccountabilityDelta, 0); err != nil {
			return nil, errors.Join(ErrFaultWindow, err)
		}
		if height+p.InnocenceWindow+maxPromote > p.EvidenceEnd(key.Term) {
			return nil, ErrFaultWindow
		}
		if proof.Message.R() > MaxAccusedRound {
			return nil, ErrAccusationRound
		}
		if getHash != nil && getHash(h) == proof.Message.Value() {
			return nil, ErrCommitted
		}
		if Guilty(db, seal) {
			return nil, ErrAlreadyGuilty
		}
		if openAccusation(db, seal) {
			return nil, ErrAccusationOpen
		}
		if u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 1)))-u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 0))) >= maxQueued {
			return nil, ErrAccusationQueue
		}
		if err := proofGas(spend, r); err != nil {
			return nil, err
		}
		t, err := finishFault(db, p, r, proof, epoch, seal, key)
		if err != nil {
			return nil, err
		}
		if !rules.VerifyAccusation(proof, t.committee) {
			return nil, ErrFaultInvalid
		}
		openAccusationRecord(db, t, reporter, height)
		addCounter(db, cBonds, bond)
		return &FaultResultB{Reward: new(big.Int)}, nil
	case rules.Innocence:
		if value.Sign() != 0 {
			return nil, ErrBondValue
		}
		if !openAccusation(db, seal) {
			return nil, ErrNoAccusation
		}
		reportedAt := u64(db.GetState(Address, slot(kAccusation, addrHash(seal), accReport))) - 1
		if height > reportedAt+p.InnocenceWindow {
			return nil, ErrAccusationLate
		}
		ruleWord := db.GetState(Address, slot(kAccusation, addrHash(seal), accRule))
		if u64(ruleWord) != uint64(proof.Rule)|h<<8 || db.GetState(Address, slot(kAccusation, addrHash(seal), accHash)) != rules.Statement(proof.Message) {
			return nil, ErrAccusationMatch
		}
		if err := proofGas(spend, r); err != nil {
			return nil, err
		}
		t, err := finishFault(db, p, r, proof, epoch, seal, key)
		if err != nil {
			return nil, err
		}
		if !rules.VerifyInnocence(proof, t.committee) {
			return nil, ErrFaultInvalid
		}
		for w := uint64(0); w < accWords; w++ {
			db.SetState(Address, slot(kAccusation, addrHash(seal), w), common.Hash{})
		}
		bondToPool(db, key.Term, bond)
		return &FaultResultB{Reward: new(big.Int)}, nil
	}
	return nil, ErrFaultInvalid
}

// finishFault builds the committee of a proof and verifies its signatures: the work which is done after the state checks.
func finishFault(db StateDB, p *Params, r *FaultReport, proof *rules.Proof, epoch uint64, seal common.Address, key TermKey) (*faultTarget, error) {
	committee, err := committeeOf(db, p, r.Seals, epoch)
	if err != nil {
		return nil, err
	}
	if err := rules.VerifyProofSignatures(committee, proof); err != nil {
		return nil, errors.Join(ErrFaultInvalid, err)
	}
	return &faultTarget{proof: proof, key: key, seal: seal, committee: committee}, nil
}

// bondToPool moves the bond of an accusation which was answered from the counter of the bonds to the pool of the term of the accused: the
// coin stays in the account, and the keys of the term share it with the fees.
func bondToPool(db StateDB, term uint64, bond *big.Int) {
	bond = heldBond(db, bond)
	_ = subCounter(db, cBonds, bond) // cannot fail: bond is at most what the counter holds
	setRewardPool(db, term, new(big.Int).Add(RewardPool(db, term), bond))
	addCounter(db, cRewards, bond)
}

// settleAccusationB is the verdict on an accusation which was not answered, on a stage B chain: the key is guilty (unless it is already, by
// another proof) and the accuser has its bond back, and the reward of a reporter unless the key was guilty already. It returns the payout.
func settleAccusationB(db StateDB, p *Params, reporter, seal common.Address) Payout {
	bond := heldBond(db, p.ReportBond())
	_ = subCounter(db, cBonds, bond) // cannot fail: bond is at most what the counter holds
	paid := new(big.Int).Set(bond)
	if key, ok := SealOwner(db, seal); ok && !Guilty(db, seal) {
		markGuiltyB(db, p, seal, key.Term, p.SlashRuleBps)
		paid.Add(paid, payReportRewardB(db, p, key.Term))
	}
	return Payout{To: reporter, Amount: paid}
}

// heldBond is the bond, or what the counter of the bonds holds if that is less (it never is: every accusation added the bond, which the
// config fixes; this keeps a payout from taking coin which belongs to a pool or a seat if the two ever disagreed).
func heldBond(db StateDB, bond *big.Int) *big.Int {
	if held := counter(db, cBonds); held.Cmp(bond) < 0 {
		return held
	}
	return bond
}
