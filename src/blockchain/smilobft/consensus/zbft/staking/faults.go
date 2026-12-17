package staking

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The rules of the paper "The latest gossip on BFT consensus" (issue 252, the accountability of Autonity's Tendermint): a key which broke
// one of them is punished like a key which signed two things (one verdict for a key: punish, evidence.go), with SlashRuleBps as the base.
// Three kinds of proof come in a transaction (operation 0x06):
//
//	misbehaviour  a proof of the fault: the punishment is at once.
//	accusation    a claim (a message which is a fault unless the accused shows the messages that justify it): the accused has
//	              InnocenceWindow blocks to answer; if it does not, the key is punished when the window ends.
//	innocence     the answer: the messages which justify the accused message. The accusation is dropped.
//
// A proof says which committee its messages are of: the VM has no committee of an old height, and the one the node holds depends on its
// head, so the chain keeps a hash of the ordered seal addresses of the committee of each epoch (RecordCommittee, at the end of the epoch
// before it, when the rules are enforced); the report carries the list, the chain checks the hash and takes the BLS key of each seal from
// the registry of the term keys. A message is of an epoch whose committee the chain recorded, in the term of the key accused, and within
// the evidence window of that term (the stake is held until then).
//
// Not here: InvalidProposer and InvalidProposal (a lottery chain lets every winner propose) and Equivocation (operation 0x05).

var (
	ErrRulesOff        = errors.New("staking: the rules of the paper are not enforced on this chain (slash-rule-bps)")
	ErrFaultInvalid    = errors.New("staking: the proof is not valid")
	ErrFaultCommittee  = errors.New("staking: the committee of the proof is not the committee of that epoch")
	ErrFaultNoCommit   = errors.New("staking: the chain has no record of the committee of that epoch (it came before the rules were enforced, or is too old)")
	ErrFaultReporter   = errors.New("staking: only a staker can report a fault")
	ErrFaultWindow     = errors.New("staking: the message is too old, too recent, or its term is over")
	ErrFaultRecovery   = errors.New("staking: no proof for an epoch with a recovery fork")
	ErrFaultOffender   = errors.New("staking: the offender is not a key of the term of the message")
	ErrAccusationRound = errors.New("staking: the round of the accused message is too high to be accused")
	ErrAccusationQueue = errors.New("staking: too many accusations wait for their window")
	ErrAccusationOpen  = errors.New("staking: the key has an accusation to answer already")
	ErrNoAccusation    = errors.New("staking: the key has no accusation to answer")
	ErrAccusationMatch = errors.New("staking: the innocence proof is not for the accusation (rule, height or message)")
	ErrAccusationLate  = errors.New("staking: the window of the accusation is over")
	ErrCommitted       = errors.New("staking: the accused message is for the block which was committed")
)

// Slot kinds of the rules.
const (
	kCommitHash = 34 // epoch -> the hash of the ordered seal addresses of its committee
	kAccusation = 35 // seal -> the open accusation (accWords words)
	kAccQueue   = 36 // index -> seal of the accusation, in the order of the blocks which carried them
	kAccMeta    = 37 // 0: head of the queue, 1: tail
)

// The words of an accusation.
const (
	accReport  = 0 // the block which carried it, plus one (0: none, answered, or punished)
	accRule    = 1 // the rule, and the height of the message above it
	accHash    = 2 // the statement of the accused message (rules.Statement): not its hash, which differs between the aggregates of two nodes
	accSender  = 3 // the reporter
	accQueueAt = 4 // the index in the queue
	accWords   = 5
)

const (
	// MaxSeals bounds the committee of a proof.
	MaxSeals = 1024
	// maxPromote is how many due accusations a block settles: the work of a block is bounded.
	maxPromote = params.ZBFTAccusationBatch
	// maxQueued bounds the accusations which wait for their window: a block settles maxPromote, so the queue is empty again in a few blocks.
	maxQueued = 1024
	// MaxAccusedRound is the highest round of a message which can be accused: a node keeps the messages of the rounds up to it, and an accusation
	// which its accused can not answer is not accepted.
	MaxAccusedRound = 100
	// stakingGasFaultBase and PerKB are the gas of operation 0x06: the committee has its keys decoded, each message and aggregate has a
	// pairing, the records are written.
	stakingGasFaultBase = 1_200_000
	stakingGasPerSeal   = 5_000
	stakingGasPerKB     = 100_000
)

// FaultGas is the gas of a report of the rules, by the size of its proof and its committee.
func FaultGas(r *FaultReport) uint64 {
	return stakingGasFaultBase + stakingGasPerSeal*uint64(len(r.Seals)) + stakingGasPerKB*uint64(len(r.Proof)/1024+1)
}

// FaultReport is the data of operation 0x06: the ordered seal addresses of the committee of the epoch of the message, and the proof.
type FaultReport struct {
	Seals []common.Address
	Proof []byte
}

// MaxFaultReportSize bounds the encoded report.
const MaxFaultReportSize = rules.MaxProofSize + MaxSeals*21 + 64

// DecodeFaultReport decodes a report, refusing what is too big or has trailing bytes.
func DecodeFaultReport(b []byte) (*FaultReport, error) {
	if len(b) > MaxFaultReportSize {
		return nil, ErrFaultInvalid
	}
	r := new(FaultReport)
	if err := rlp.DecodeBytes(b, r); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFaultInvalid, err)
	}
	if len(r.Seals) == 0 || len(r.Seals) > MaxSeals {
		return nil, ErrFaultInvalid
	}
	return r, nil
}

// EncodeFaultReport is the data of the transaction.
func EncodeFaultReport(r *FaultReport) ([]byte, error) { return rlp.EncodeToBytes(r) }

// FaultsOn says whether the rules are enforced.
func (p *Params) FaultsOn() bool { return p.TermLength > 0 && p.SlashRuleBps > 0 }

func sealsHash(seals []common.Address) common.Hash {
	b := make([]byte, 0, len(seals)*common.AddressLength)
	for _, s := range seals {
		b = append(b, s.Bytes()...)
	}
	return crypto.Keccak256Hash(b)
}

// RecordCommittee keeps the hash of the committee of an epoch (the seal addresses in the order of the committee), and drops the one of an
// epoch which no proof can be about any more. Called when the epoch is made (the block before its first one), only on a chain which
// enforces the rules.
func RecordCommittee(db StateDB, p *Params, epoch uint64, seals []common.Address) {
	if !p.FaultsOn() {
		return
	}
	Init(db)
	db.SetState(Address, slot(kCommitHash, hashOfU64(epoch), 0), sealsHash(seals))
	// the keys of a term are kept until the end of its evidence window: a message of an epoch of that term can be reported until then
	keep := (p.TermLength+p.UnbondingPeriod)/p.EpochPeriod + 3
	if epoch >= keep {
		db.SetState(Address, slot(kCommitHash, hashOfU64(epoch-keep), 0), common.Hash{})
	}
}

// CommitteeHash is the recorded hash of the committee of an epoch.
func CommitteeHash(db StateDB, epoch uint64) (common.Hash, bool) {
	h := db.GetState(Address, slot(kCommitHash, hashOfU64(epoch), 0))
	return h, h != (common.Hash{})
}

// RecoveryEpoch says whether a recovery fork of the chain is in the epoch (the committee of such an epoch is not the recorded one).
func (p *Params) RecoveryEpoch(epoch uint64) bool {
	for _, r := range p.RecoveryBlocks {
		if p.EpochOf(r) == epoch {
			return true
		}
	}
	return false
}

// committeeOf is the committee a proof says its messages are of, checked against the hash of the chain. The keys are those of the registry.
func committeeOf(db StateDB, p *Params, seals []common.Address, epoch uint64) (*types.Committee, error) {
	want, ok := CommitteeHash(db, epoch)
	if !ok {
		return nil, ErrFaultNoCommit
	}
	if sealsHash(seals) != want {
		return nil, ErrFaultCommittee
	}
	members := make([]types.CommitteeMember, len(seals))
	for i, seal := range seals {
		key, ok := SealOwner(db, seal)
		if !ok {
			return nil, ErrUnknownSeal
		}
		members[i] = types.CommitteeMember{Address: seal, VotingPower: big.NewInt(1), ConsensusKeyBytes: append([]byte(nil), key.BLS...)}
	}
	committee := &types.Committee{Members: members}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFaultInvalid, err)
	}
	return committee, nil
}

// faultTarget is what the proof is about once the committee is known: the key accused and the proof, signatures verified.
type faultTarget struct {
	proof     *rules.Proof
	key       TermKey
	seal      common.Address
	committee *types.Committee
}

// faultHead is what a report says before its committee is built: the proof decoded, the height and the epoch checked. The same for stage A
// and stage B.
func faultHead(p *Params, r *FaultReport, height uint64) (*rules.Proof, uint64, error) {
	proof, err := rules.DecodeProof(r.Proof)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrFaultInvalid, err)
	}
	if proof.Message == nil || proof.Message.H() == 0 || proof.Message.R() < 0 {
		return nil, 0, ErrFaultInvalid
	}
	h := proof.Message.H()
	// the rules judge a message of the past (and the height is kept in the record of an accusation with its rule)
	if h >= height || h >= 1<<56 {
		return nil, 0, ErrFaultWindow
	}
	epoch := p.EpochOf(h)
	if p.RecoveryEpoch(epoch) {
		return nil, 0, ErrFaultRecovery
	}
	return proof, epoch, nil
}

// faultOffender is the key a proof accuses, when the committee it names is the one of the chain (its hash is checked, the signatures are not):
// cheap, so that the state checks of a report which anyone may send run before the pairings.
func faultOffender(db StateDB, p *Params, r *FaultReport, proof *rules.Proof, epoch uint64) (common.Address, TermKey, error) {
	want, ok := CommitteeHash(db, epoch)
	if !ok {
		return common.Address{}, TermKey{}, ErrFaultNoCommit
	}
	if sealsHash(r.Seals) != want {
		return common.Address{}, TermKey{}, ErrFaultCommittee
	}
	if proof.OffenderIndex < 0 || proof.OffenderIndex >= len(r.Seals) {
		return common.Address{}, TermKey{}, ErrFaultInvalid
	}
	seal := r.Seals[proof.OffenderIndex]
	key, ok := SealOwner(db, seal)
	if !ok {
		return common.Address{}, TermKey{}, ErrUnknownSeal
	}
	if key.Term != p.TermOf(proof.Message.H()) {
		return common.Address{}, TermKey{}, ErrFaultOffender
	}
	return seal, key, nil
}

func checkFault(db StateDB, p *Params, reporter common.Address, r *FaultReport, height uint64) (*faultTarget, error) {
	if !p.FaultsOn() {
		return nil, ErrRulesOff
	}
	if Stake(db, p, reporter).Sign() <= 0 {
		return nil, ErrFaultReporter
	}
	proof, epoch, err := faultHead(p, r, height)
	if err != nil {
		return nil, err
	}
	committee, err := committeeOf(db, p, r.Seals, epoch)
	if err != nil {
		return nil, err
	}
	if err := rules.VerifyProofSignatures(committee, proof); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFaultInvalid, err)
	}
	seal := committee.Members[proof.OffenderIndex].Address
	key, ok := SealOwner(db, seal)
	if !ok {
		return nil, ErrUnknownSeal
	}
	if key.Term != p.TermOf(proof.Message.H()) {
		return nil, ErrFaultOffender
	}
	return &faultTarget{proof: proof, key: key, seal: seal, committee: committee}, nil
}

// ReportFault handles an operation 0x06 of a staker: a proof of a fault, an accusation, or an innocence proof. getHash is the hash of a
// block of the chain (the accused message must not be for the block which was committed at its height). It returns the penalty of a proof
// of a fault (0 for an accusation and an innocence proof) and the staker which owes it.
func ReportFault(db StateDB, p *Params, reporter common.Address, r *FaultReport, height uint64, getHash func(uint64) common.Hash) (*big.Int, common.Address, error) {
	t, err := checkFault(db, p, reporter, r, height)
	if err != nil {
		return nil, common.Address{}, err
	}
	h := t.proof.Message.H()
	switch t.proof.Type {
	case rules.Misbehaviour:
		// the stake of the accused is held until the end of its evidence window: the proof is of a message in that window
		if height > p.EvidenceEnd(t.key.Term) || height-h > p.AccountabilityRange {
			return nil, common.Address{}, ErrFaultWindow
		}
		if Guilty(db, t.seal) {
			return nil, common.Address{}, ErrAlreadyGuilty
		}
		if !rules.VerifyMisbehaviour(t.proof, t.committee) {
			return nil, common.Address{}, ErrFaultInvalid
		}
		return punish(db, p, reporter, t.seal, t.key, height, p.SlashRuleBps), t.key.Staker, nil
	case rules.Accusation:
		if err := rules.PreVerifyAccusation(h, height, p.AccountabilityRange, p.AccountabilityDelta, 0); err != nil {
			return nil, common.Address{}, fmt.Errorf("%w: %v", ErrFaultWindow, err)
		}
		// the accusation is settled while the stake is held and the record of the key is there
		if height+p.InnocenceWindow+maxPromote > p.EvidenceEnd(t.key.Term) {
			return nil, common.Address{}, ErrFaultWindow
		}
		if t.proof.Message.R() > MaxAccusedRound {
			return nil, common.Address{}, ErrAccusationRound
		}
		if getHash != nil && getHash(h) == t.proof.Message.Value() {
			return nil, common.Address{}, ErrCommitted
		}
		if Guilty(db, t.seal) {
			return nil, common.Address{}, ErrAlreadyGuilty
		}
		if openAccusation(db, t.seal) {
			return nil, common.Address{}, ErrAccusationOpen
		}
		if u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 1)))-u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 0))) >= maxQueued {
			return nil, common.Address{}, ErrAccusationQueue
		}
		if !rules.VerifyAccusation(t.proof, t.committee) {
			return nil, common.Address{}, ErrFaultInvalid
		}
		openAccusationRecord(db, t, reporter, height)
		return new(big.Int), common.Address{}, nil
	case rules.Innocence:
		if !openAccusation(db, t.seal) {
			return nil, common.Address{}, ErrNoAccusation
		}
		s := slot(kAccusation, addrHash(t.seal), accReport)
		reportedAt := u64(db.GetState(Address, s)) - 1
		if height > reportedAt+p.InnocenceWindow {
			return nil, common.Address{}, ErrAccusationLate
		}
		ruleWord := db.GetState(Address, slot(kAccusation, addrHash(t.seal), accRule))
		if u64(ruleWord) != uint64(t.proof.Rule)|h<<8 || db.GetState(Address, slot(kAccusation, addrHash(t.seal), accHash)) != rules.Statement(t.proof.Message) {
			return nil, common.Address{}, ErrAccusationMatch
		}
		if !rules.VerifyInnocence(t.proof, t.committee) {
			return nil, common.Address{}, ErrFaultInvalid
		}
		// answered: the accusation is gone (its entry in the queue is skipped when it is due)
		for w := uint64(0); w < accWords; w++ {
			db.SetState(Address, slot(kAccusation, addrHash(t.seal), w), common.Hash{})
		}
		return new(big.Int), common.Address{}, nil
	}
	return nil, common.Address{}, ErrFaultInvalid
}

func openAccusation(db StateDB, seal common.Address) bool {
	return u64(db.GetState(Address, slot(kAccusation, addrHash(seal), accReport))) != 0
}

func openAccusationRecord(db StateDB, t *faultTarget, reporter common.Address, height uint64) {
	Init(db)
	a := addrHash(t.seal)
	h := t.proof.Message.H()
	db.SetState(Address, slot(kAccusation, a, accReport), hashOfU64(height+1))
	db.SetState(Address, slot(kAccusation, a, accRule), hashOfU64(uint64(t.proof.Rule)|h<<8))
	db.SetState(Address, slot(kAccusation, a, accHash), rules.Statement(t.proof.Message))
	db.SetState(Address, slot(kAccusation, a, accSender), common.BytesToHash(reporter.Bytes()))
	tail := u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 1)))
	db.SetState(Address, slot(kAccQueue, common.Hash{}, tail), common.BytesToHash(t.seal.Bytes()))
	db.SetState(Address, slot(kAccusation, a, accQueueAt), hashOfU64(tail+1))
	db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(tail+1))
}

// Accusation is an open accusation (for the RPC and the node).
type Accusation struct {
	Seal         common.Address
	Reported     uint64 // the block which carried it
	Rule         rules.Rule
	Height       uint64      // the height of the accused message
	Statement    common.Hash // rules.Statement of the accused message
	Reporter     common.Address
	DueAtOrAfter uint64
}

// OpenAccusation is the accusation of a key which it has to answer, if there is one.
func OpenAccusation(db StateDB, p *Params, seal common.Address) (*Accusation, bool) {
	if !openAccusation(db, seal) {
		return nil, false
	}
	a := addrHash(seal)
	rep := u64(db.GetState(Address, slot(kAccusation, a, accReport))) - 1
	rw := u64(db.GetState(Address, slot(kAccusation, a, accRule)))
	return &Accusation{
		Seal: seal, Reported: rep, Rule: rules.Rule(rw & 0xff), Height: rw >> 8,
		Statement:    db.GetState(Address, slot(kAccusation, a, accHash)),
		Reporter:     common.BytesToAddress(db.GetState(Address, slot(kAccusation, a, accSender)).Bytes()),
		DueAtOrAfter: rep + p.InnocenceWindow,
	}, true
}

// ProcessAccusations settles the accusations whose window is over and which were not answered: the key is punished (once, as for any
// proof), the reporter is paid as for a proof. Called by the block, only on a chain which enforces the rules; it does at most maxPromote.
func ProcessAccusations(db StateDB, p *Params, height uint64) []Payout {
	if !p.FaultsOn() {
		return nil
	}
	var payouts []Payout
	head := u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 0)))
	tail := u64(db.GetState(Address, slot(kAccMeta, common.Hash{}, 1)))
	if head == tail {
		return nil
	}
	done := 0
	for head < tail && done < maxPromote {
		q := slot(kAccQueue, common.Hash{}, head)
		seal := common.BytesToAddress(db.GetState(Address, q).Bytes())
		a := addrHash(seal)
		// the queue is in the order of the blocks: the first which is not due ends the work
		rep := u64(db.GetState(Address, slot(kAccusation, a, accReport)))
		at := u64(db.GetState(Address, slot(kAccusation, a, accQueueAt)))
		if rep != 0 && at == head+1 && rep-1+p.InnocenceWindow > height {
			break
		}
		db.SetState(Address, q, common.Hash{})
		head++
		done++
		if rep == 0 || at != head { // answered, or the entry of an older accusation of the key
			continue
		}
		reporter := common.BytesToAddress(db.GetState(Address, slot(kAccusation, a, accSender)).Bytes())
		for w := uint64(0); w < accWords; w++ {
			db.SetState(Address, slot(kAccusation, a, w), common.Hash{})
		}
		if p.StageB {
			payouts = append(payouts, settleAccusationB(db, p, reporter, seal))
			continue
		}
		key, ok := SealOwner(db, seal)
		if !ok || Guilty(db, seal) {
			continue
		}
		punish(db, p, reporter, seal, key, height, p.SlashRuleBps)
	}
	db.SetState(Address, slot(kAccMeta, common.Hash{}, 0), hashOfU64(head))
	return payouts
}
