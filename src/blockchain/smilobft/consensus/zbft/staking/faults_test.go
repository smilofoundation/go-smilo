package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// faultParams: four keys of the term 0 (terms of 100 blocks, epochs of 20), the rules enforced (a fault costs 20% of the stake), an
// accusation has 30 blocks to be answered, messages of 5 to 96 blocks old can be accused.
func faultParams() *Params {
	p := *slashParams
	p.UnbondingPeriod = 1000
	p.EpochPeriod = 20
	p.SlashRuleBps = 2000
	p.InnocenceWindow = 30
	p.AccountabilityRange = 128
	p.AccountabilityDelta = 5
	p.SlashCorrelationBps = 100
	return &p
}

type faultFixture struct {
	t         *testing.T
	db        *memState
	p         *Params
	stakers   []actor
	bks       []blst.SecretKey
	seals     []common.Address
	committee *types.Committee
	reporter  actor
}

func newFaultFixture(t *testing.T, p *Params) *faultFixture {
	f := &faultFixture{t: t, db: newMem(), p: p}
	for i := 0; i < 4; i++ {
		a := newActor(t, i)
		require.NoError(t, Bond(f.db, p, a.addr, big.NewInt(3000), a.key, a.pop(p)))
		in, bk := termKeySecret(t, p, a.addr)
		require.NoError(t, InitGenesisTermKeys(f.db, p, a.addr, []TermKeyInput{in}))
		f.stakers = append(f.stakers, a)
		f.bks = append(f.bks, bk)
		f.seals = append(f.seals, in.Seal)
	}
	f.reporter = newActor(t, 9)
	require.NoError(t, Bond(f.db, p, f.reporter.addr, big.NewInt(1000), f.reporter.key, f.reporter.pop(p)))
	// the record is written as the chain does with the rules on (a test of a chain with the rules off still has the keys)
	on := *p
	on.SlashRuleBps = 2000
	RecordCommittee(f.db, &on, 0, f.seals)
	c, err := committeeOf(f.db, p, f.seals, 0)
	require.NoError(t, err)
	f.committee = c
	return f
}

func (f *faultFixture) signer(i int) message.Signer {
	bk := f.bks[i]
	return func(h common.Hash) blst.Signature { return bk.Sign(h[:]) }
}

func (f *faultFixture) member(i int) *types.CommitteeMember { return &f.committee.Members[i] }

func (f *faultFixture) prevote(i int, r int64, h uint64, v common.Hash) *message.Prevote {
	return message.NewPrevote(r, h, v, f.signer(i), f.member(i), f.committee.Len())
}

func (f *faultFixture) precommit(i int, r int64, h uint64, v common.Hash) *message.Precommit {
	return message.NewPrecommit(r, h, v, f.signer(i), f.member(i), f.committee.Len())
}

func (f *faultFixture) proposal(i int, r int64, h uint64, vr int64, number uint64) *message.LightProposal {
	block := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).SetUint64(number)})
	return message.NewPropose(r, h, vr, block, f.signer(i), f.member(i)).ToLight()
}

func (f *faultFixture) report(proof *rules.Proof) *FaultReport {
	raw, err := rules.EncodeProof(proof)
	require.NoError(f.t, err)
	return &FaultReport{Seals: f.seals, Proof: raw}
}

// pn is a proof of the rule PN by key 0: a new proposal (valid round nil) of round 1 after a precommit for a value at round 0.
func (f *faultFixture) pn(h uint64) *rules.Proof {
	return &rules.Proof{Type: rules.Misbehaviour, Rule: rules.PN, Message: f.proposal(0, 1, h, -1, h), OffenderIndex: 0,
		Evidences: []message.Msg{f.precommit(0, 0, h, hashA)}}
}

// po is an accusation of the rule PO against key 0: an old proposal (valid round 0) of round 1.
func (f *faultFixture) po(h uint64) (*rules.Proof, *message.LightProposal) {
	prop := f.proposal(0, 1, h, 0, h)
	return &rules.Proof{Type: rules.Accusation, Rule: rules.PO, Message: prop, OffenderIndex: 0}, prop
}

// innocencePO is the answer: a quorum of prevotes for the value of the proposal at its valid round.
func (f *faultFixture) innocencePO(prop *message.LightProposal, h uint64, n int) *rules.Proof {
	votes := make([]message.Vote, n)
	for i := 0; i < n; i++ {
		votes[i] = f.prevote(i, 0, h, prop.Value())
	}
	return &rules.Proof{Type: rules.Innocence, Rule: rules.PO, Message: prop, OffenderIndex: 0, Evidences: []message.Msg{message.AggregatePrevotesSingle(votes)}}
}

func TestFaultMisbehaviourPunishesLikeAnEquivocation(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	total := sumCounters(f.db)
	penalty, staker, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(f.pn(5)), 10, nil)
	require.NoError(t, err)
	require.Equal(t, f.stakers[0].addr, staker)
	require.Equal(t, int64(600), penalty.Int64(), "20%% of 3 seats of 1000")
	require.True(t, Guilty(f.db, f.seals[0]))
	require.False(t, Guilty(f.db, f.seals[1]))
	e, _ := Debts(f.db, f.stakers[0].addr)
	require.Equal(t, int64(600), e.Int64())
	require.True(t, Jailed(f.db, f.stakers[0].addr, 1))
	require.Equal(t, int64(60), Credit(f.db, f.reporter.addr).Int64(), "10%% of the penalty, as for an equivocation")
	require.Equal(t, total, sumCounters(f.db))

	// a key is guilty once: the same proof, another, and an equivocation of the same key
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(f.pn(6)), 11, nil)
	requireIs(t, err, ErrAlreadyGuilty)
	bk := f.bks[0]
	ev := &Equivocation{Seal: f.seals[0], A: vote(t, bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, bk, message.PrevoteCode, 5, 1, hashB)}
	_, err = ReportEquivocation(f.db, f.p, f.reporter.addr, ev, 12)
	requireIs(t, err, ErrAlreadyGuilty)
}

func TestFaultAndEquivocationShareOneVerdictPerKey(t *testing.T) {
	// the equivocation comes first: the proof of a rule fault of the same key is refused
	f := newFaultFixture(t, faultParams())
	bk := f.bks[0]
	ev := &Equivocation{Seal: f.seals[0], A: vote(t, bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, bk, message.PrevoteCode, 5, 1, hashB)}
	_, err := ReportEquivocation(f.db, f.p, f.reporter.addr, ev, 10)
	require.NoError(t, err)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(f.pn(5)), 11, nil)
	requireIs(t, err, ErrAlreadyGuilty)
	// and the second key of the term pays the correlation, as for two equivocations
	proof := f.pn(5)
	proof.Message = f.proposal(1, 1, 5, -1, 5)
	proof.OffenderIndex = 1
	proof.Evidences = []message.Msg{f.precommit(1, 0, 5, hashA)}
	penalty, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(proof), 12, nil)
	require.NoError(t, err)
	require.Equal(t, int64(660), penalty.Int64(), "630 (the base of the rule and the correlation of the key reported before) and 30 more for the staker of the first")
}

func TestFaultRefusals(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	rep := f.report(f.pn(5))
	type tc struct {
		name   string
		mod    func(r *FaultReport) (*FaultReport, common.Address, uint64)
		target error
	}
	for _, c := range []tc{
		{"not a staker", func(r *FaultReport) (*FaultReport, common.Address, uint64) { return r, common.Address{0x99}, 10 }, ErrFaultReporter},
		{"a message of the future", func(r *FaultReport) (*FaultReport, common.Address, uint64) { return r, f.reporter.addr, 5 }, ErrFaultWindow},
		{"too old for a misbehaviour", func(r *FaultReport) (*FaultReport, common.Address, uint64) { return r, f.reporter.addr, 5 + 129 }, ErrFaultWindow},
		{"the committee in another order", func(r *FaultReport) (*FaultReport, common.Address, uint64) {
			s := append([]common.Address{}, r.Seals...)
			s[0], s[1] = s[1], s[0]
			return &FaultReport{Seals: s, Proof: r.Proof}, f.reporter.addr, 10
		}, ErrFaultCommittee},
		{"a committee without a member", func(r *FaultReport) (*FaultReport, common.Address, uint64) {
			return &FaultReport{Seals: r.Seals[:3], Proof: r.Proof}, f.reporter.addr, 10
		}, ErrFaultCommittee},
		{"an epoch the chain has no record of", func(r *FaultReport) (*FaultReport, common.Address, uint64) {
			// a message of the epoch 1 (heights 21 to 40): no hash recorded
			return f.report(f.pn(25)), f.reporter.addr, 30
		}, ErrFaultNoCommit},
		{"garbage", func(r *FaultReport) (*FaultReport, common.Address, uint64) {
			return &FaultReport{Seals: r.Seals, Proof: []byte{1, 2, 3}}, f.reporter.addr, 10
		}, ErrFaultInvalid},
		{"empty proof", func(r *FaultReport) (*FaultReport, common.Address, uint64) {
			return &FaultReport{Seals: r.Seals}, f.reporter.addr, 10
		}, ErrFaultInvalid},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, reporter, height := c.mod(rep)
			_, _, err := ReportFault(f.db, f.p, reporter, r, height, nil)
			requireIs(t, err, c.target)
			require.False(t, Guilty(f.db, f.seals[0]), "nothing was punished")
		})
	}

	// the proof is not a fault: no precommit before the proposal
	bad := f.pn(5)
	bad.Evidences = []message.Msg{f.precommit(0, 0, 5, common.Hash{})} // a nil precommit
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(bad), 10, nil)
	requireIs(t, err, ErrFaultInvalid)
	// the rules which are not for this operation: Equivocation, InvalidProposer, InvalidProposal, C1 (an accusation rule only)
	for _, rule := range []rules.Rule{7, 8, 9, rules.C1, 200} {
		w := f.pn(5)
		w.Rule = rule
		_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(w), 10, nil)
		requireIs(t, err, ErrFaultInvalid)
	}
	// a message signed by a key which is not in the committee of the report: the offender's index is the third, the signer the first
	wrong := f.pn(5)
	wrong.OffenderIndex = 2
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(wrong), 10, nil)
	requireIs(t, err, ErrFaultInvalid)
	require.False(t, Guilty(f.db, f.seals[0]))
	require.False(t, Guilty(f.db, f.seals[2]))
	// and the same proof is good for the right report
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, rep, 10, nil)
	require.NoError(t, err)
}

func TestFaultRulesOffIsRefused(t *testing.T) {
	p := faultParams()
	p.SlashRuleBps = 0
	f := newFaultFixture(t, p)
	_, _, err := ReportFault(f.db, p, f.reporter.addr, f.report(f.pn(5)), 10, nil)
	requireIs(t, err, ErrRulesOff)
}

func TestFaultRecoveryEpochIsRefused(t *testing.T) {
	p := faultParams()
	p.RecoveryBlocks = []uint64{18} // the epoch 0 holds a fork
	f := newFaultFixture(t, p)
	_, _, err := ReportFault(f.db, p, f.reporter.addr, f.report(f.pn(5)), 10, nil)
	requireIs(t, err, ErrFaultRecovery)
}

func TestAccusationUnansweredIsPunishedWhenTheWindowEnds(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, _ := f.po(5)
	total := sumCounters(f.db)
	penalty, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	require.Zero(t, penalty.Sign(), "an accusation punishes nothing yet")
	require.False(t, Guilty(f.db, f.seals[0]))
	a, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	require.Equal(t, rules.PO, a.Rule)
	require.Equal(t, uint64(5), a.Height)
	require.Equal(t, uint64(20), a.Reported)
	require.Equal(t, f.reporter.addr, a.Reporter)
	require.Equal(t, uint64(50), a.DueAtOrAfter)

	// one accusation for a key at a time, by anybody
	again, _ := f.po(6)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(again), 21, nil)
	requireIs(t, err, ErrAccusationOpen)

	// the window is 30 blocks: nothing before the block 50
	ProcessAccusations(f.db, f.p, 49)
	require.False(t, Guilty(f.db, f.seals[0]))
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	ProcessAccusations(f.db, f.p, 50)
	require.True(t, Guilty(f.db, f.seals[0]))
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok, "settled")
	e, _ := Debts(f.db, f.stakers[0].addr)
	require.Equal(t, int64(600), e.Int64())
	require.Equal(t, int64(60), Credit(f.db, f.reporter.addr).Int64(), "the reporter of the accusation is paid as for a proof")
	require.Equal(t, total, sumCounters(f.db))

	// once: later blocks do nothing more
	ProcessAccusations(f.db, f.p, 51)
	ProcessAccusations(f.db, f.p, 500)
	e2, _ := Debts(f.db, f.stakers[0].addr)
	require.Equal(t, e, e2)
	// and the key can not be accused again, it is guilty
	more, _ := f.po(7)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(more), 60, nil)
	requireIs(t, err, ErrAlreadyGuilty)
}

func TestAccusationAnsweredIsDropped(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, prop := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)

	// not a quorum of prevotes (two of four): not an innocence proof
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(f.innocencePO(prop, 5, 2)), 25, nil)
	requireIs(t, err, ErrFaultInvalid)
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok, "a bad answer changes nothing")

	// an answer to another message of the key: a different height
	otherAcc, otherProp := f.po(6)
	_ = otherAcc
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(f.innocencePO(otherProp, 6, 3)), 25, nil)
	requireIs(t, err, ErrAccusationMatch)

	// the answer, from anybody who is a staker: the key is not punished
	_, _, err = ReportFault(f.db, f.p, f.stakers[2].addr, f.report(f.innocencePO(prop, 5, 3)), 49, nil)
	require.NoError(t, err)
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok)
	ProcessAccusations(f.db, f.p, 50)
	ProcessAccusations(f.db, f.p, 51)
	require.False(t, Guilty(f.db, f.seals[0]))
	e, _ := Debts(f.db, f.stakers[0].addr)
	require.Zero(t, e.Sign())
	require.Zero(t, Credit(f.db, f.reporter.addr).Sign())

	// no accusation any more: the answer is refused; the key can be accused again, about another message
	_, _, err = ReportFault(f.db, f.p, f.stakers[2].addr, f.report(f.innocencePO(prop, 5, 3)), 50, nil)
	requireIs(t, err, ErrNoAccusation)
	next, _ := f.po(7)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(next), 51, nil)
	require.NoError(t, err)
}

func TestInnocenceAfterTheWindowIsRefused(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, prop := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(f.innocencePO(prop, 5, 3)), 51, nil)
	requireIs(t, err, ErrAccusationLate)
	// the last block of the window is still good (the transaction runs before the settlement of the block)
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(f.innocencePO(prop, 5, 3)), 50, nil)
	require.NoError(t, err)
	ProcessAccusations(f.db, f.p, 50)
	require.False(t, Guilty(f.db, f.seals[0]))
}

func TestAccusationWindowsAndTheCommittedBlock(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, prop := f.po(5)
	// at least delta (5) blocks old: the message of the height 5 at the height 10 is not
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 10, nil)
	requireIs(t, err, ErrFaultWindow)
	// not older than three quarters of the range (96)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 5+97, nil)
	requireIs(t, err, ErrFaultWindow)
	// the message is of the block which was committed at its height: it is not a fault
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 30, func(uint64) common.Hash { return prop.Value() })
	requireIs(t, err, ErrCommitted)
	// another block was committed
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 30, func(uint64) common.Hash { return hashB })
	require.NoError(t, err)
}

func TestAccusationNeedsTheStakeToBeHeldUntilItIsSettled(t *testing.T) {
	p := faultParams()
	p.UnbondingPeriod = 200 // the evidence window of the term 0 ends at the block 300
	f := newFaultFixture(t, p)
	require.Equal(t, uint64(300), p.EvidenceEnd(0))
	RecordCommittee(f.db, p, p.EpochOf(100), f.seals) // the message is of the epoch 4: the chain recorded its committee
	acc, _ := f.po(100)
	// the window (30) and the room of the queue (128) must fit before the end: 300-158 = 142
	_, _, err := ReportFault(f.db, p, f.reporter.addr, f.report(acc), 143, nil)
	requireIs(t, err, ErrFaultWindow)
	_, _, err = ReportFault(f.db, p, f.reporter.addr, f.report(acc), 142, nil)
	require.NoError(t, err)
}

func TestAccusationOfAKeyThatIsPunishedMeanwhileDoesNotCostTwice(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, _ := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	// a proof of a fault of the same key arrives in the window
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(f.pn(5)), 30, nil)
	require.NoError(t, err)
	before, _ := Debts(f.db, f.stakers[0].addr)
	credit := Credit(f.db, f.reporter.addr)
	ProcessAccusations(f.db, f.p, 50)
	after, _ := Debts(f.db, f.stakers[0].addr)
	require.Equal(t, before, after, "the key was punished once")
	require.Equal(t, credit, Credit(f.db, f.reporter.addr))
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok)
}

func TestProcessAccusationsIsBoundedAndInOrder(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	// more accusations than a block settles: written as the transactions would (the verification is tested above)
	n := 50 + maxPromote + 7
	seals := make([]common.Address, n)
	for i := range seals {
		seals[i] = common.BytesToAddress([]byte{0xcc, byte(i >> 8), byte(i)})
		a := addrHash(seals[i])
		f.db.SetState(Address, slot(kAccusation, a, accReport), hashOfU64(uint64(100+i/50)+1))
		f.db.SetState(Address, slot(kAccusation, a, accQueueAt), hashOfU64(uint64(i)+1))
		f.db.SetState(Address, slot(kAccQueue, common.Hash{}, uint64(i)), common.BytesToHash(seals[i].Bytes()))
	}
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(uint64(n)))
	head := func() uint64 { return u64(f.db.GetState(Address, slot(kAccMeta, common.Hash{}, 0))) }

	ProcessAccusations(f.db, f.p, 100+30-1) // the first is reported at 100: due at 130
	require.Zero(t, head())
	ProcessAccusations(f.db, f.p, 100+30)
	require.Equal(t, uint64(50), head(), "the accusations reported at 100 are due, the ones of 101 are not")
	ProcessAccusations(f.db, f.p, 100+30+1000)
	require.Equal(t, uint64(50+maxPromote), head(), "a block settles at most maxPromote")
	ProcessAccusations(f.db, f.p, 100+30+1001)
	require.Equal(t, uint64(n), head())
	for _, s := range seals {
		require.False(t, openAccusation(f.db, s))
	}
	// the queue is empty: nothing is written any more
	before := len(f.db.storage)
	ProcessAccusations(f.db, f.p, 100+30+1002)
	require.Equal(t, before, len(f.db.storage))
}

func TestRulesOffWritesNothing(t *testing.T) {
	p := faultParams()
	p.SlashRuleBps = 0
	db := newMem()
	RecordCommittee(db, p, 3, []common.Address{{1}, {2}, {3}, {4}})
	ProcessAccusations(db, p, 100)
	require.Empty(t, db.storage, "a chain which does not enforce the rules keeps its state as it was")
}

func TestCommitteeRecordIsBounded(t *testing.T) {
	p := faultParams()
	db := newMem()
	seals := []common.Address{{1}, {2}, {3}, {4}}
	keep := (p.TermLength+p.UnbondingPeriod)/p.EpochPeriod + 3 // 58
	for e := uint64(0); e < 200; e++ {
		RecordCommittee(db, p, e, append(seals, common.BytesToAddress([]byte{byte(e)})))
	}
	n := 0
	for e := uint64(0); e < 200; e++ {
		if _, ok := CommitteeHash(db, e); ok {
			n++
			require.Greater(t, e, uint64(199)-keep, "old epochs are dropped")
		}
	}
	require.Equal(t, int(keep), n)
}

func TestFaultReportEncoding(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	r := f.report(f.pn(5))
	raw, err := EncodeFaultReport(r)
	require.NoError(t, err)
	back, err := DecodeFaultReport(raw)
	require.NoError(t, err)
	require.Equal(t, r.Seals, back.Seals)
	require.Equal(t, r.Proof, back.Proof)
	_, err = DecodeFaultReport(append(raw, 0))
	require.Error(t, err, "trailing bytes")
	_, err = DecodeFaultReport(make([]byte, MaxFaultReportSize+1))
	requireIs(t, err, ErrFaultInvalid)
	empty, _ := EncodeFaultReport(&FaultReport{Proof: []byte{1}})
	_, err = DecodeFaultReport(empty)
	requireIs(t, err, ErrFaultInvalid)
	many := make([]common.Address, MaxSeals+1)
	big, _ := EncodeFaultReport(&FaultReport{Seals: many, Proof: []byte{1}})
	_, err = DecodeFaultReport(big)
	requireIs(t, err, ErrFaultInvalid)
	require.Greater(t, FaultGas(r), FaultGas(&FaultReport{Seals: r.Seals[:1], Proof: []byte{1}}), "the gas follows the size")
}

func TestFaultOfAKeyOfAnotherTermIsRefused(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	// the record of the key says another term than the one of the message (the committee hash of the epoch lists it)
	f.db.SetState(Address, slot(kSealInfo, addrHash(f.seals[0]), 1), hashOfU64(1))
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(f.pn(5)), 10, nil)
	requireIs(t, err, ErrFaultOffender)
	require.False(t, Guilty(f.db, f.seals[0]))
}

func TestInnocenceIsForTheMessageOfTheAccusation(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, _ := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	// the same key, rule and height, another proposal: a different message
	other := f.proposal(0, 1, 5, 0, 500)
	_, _, err = ReportFault(f.db, f.p, f.stakers[1].addr, f.report(f.innocencePO(other, 5, 3)), 25, nil)
	requireIs(t, err, ErrAccusationMatch)
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	// the same message and height, another rule: PVN has no accusation of this key
	w := f.innocencePO(f.proposal(0, 1, 5, 0, 5), 5, 3)
	w.Rule = rules.PVN
	_, _, err = ReportFault(f.db, f.p, f.stakers[1].addr, f.report(w), 25, nil)
	require.Error(t, err)
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
}

func TestAnAnsweredAccusationEntryDoesNotSettleTheNextOne(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, prop := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	_, _, err = ReportFault(f.db, f.p, f.stakers[1].addr, f.report(f.innocencePO(prop, 5, 3)), 25, nil)
	require.NoError(t, err)
	// the same key is accused again: its entry is the second of the queue, the first is the answered one
	next, _ := f.po(6)
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(next), 40, nil)
	require.NoError(t, err)
	ProcessAccusations(f.db, f.p, 50) // the answered entry is due, the second accusation is not (due at 70)
	require.False(t, Guilty(f.db, f.seals[0]))
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	ProcessAccusations(f.db, f.p, 69)
	require.False(t, Guilty(f.db, f.seals[0]))
	ProcessAccusations(f.db, f.p, 70)
	require.True(t, Guilty(f.db, f.seals[0]))
}

func TestInnocenceIsForTheRuleOfTheAccusation(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	// the old proposal of round 1 (valid round 0) and the prevote of key 0 for it
	prop := f.proposal(1, 1, 5, 0, 5)
	prevote := f.prevote(0, 1, 5, prop.Value())
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: prevote, OffenderIndex: 0}
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	votes := []message.Vote{f.prevote(0, 0, 5, prop.Value()), f.prevote(1, 0, 5, prop.Value()), f.prevote(2, 0, 5, prop.Value())}
	// a valid answer to the rule PVO about the same prevote: it is not the answer to the rule of the accusation
	ans := &rules.Proof{Type: rules.Innocence, Rule: rules.PVO, Message: prevote, OffenderIndex: 0,
		Evidences: []message.Msg{prop, message.AggregatePrevotesSingle(votes)}}
	_, _, err = ReportFault(f.db, f.p, f.stakers[1].addr, f.report(ans), 25, nil)
	requireIs(t, err, ErrAccusationMatch)
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
}

// An accusation is answered with the statement the key made, not with the message which the accuser holds: the accuser's aggregate of the
// prevote has other signers in it and another hash than the vote of the key itself. A statement of another round or value does not answer it.
func TestInnocenceMatchesTheStatementNotTheAggregate(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	prop := f.proposal(1, 0, 5, -1, 5) // a new proposal of round 0
	v := prop.Value()
	aggregate := message.AggregatePrevotesSingle([]message.Vote{f.prevote(0, 0, 5, v), f.prevote(1, 0, 5, v)})
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: aggregate, OffenderIndex: 0}
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
	got, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	own := f.prevote(0, 0, 5, v)
	require.NotEqual(t, aggregate.Hash(), own.Hash(), "the hash differs")
	require.Equal(t, rules.Statement(aggregate), got.Statement)
	require.Equal(t, rules.Statement(own), got.Statement, "the statement does not")

	answer := func(m message.Msg) *rules.Proof {
		return &rules.Proof{Type: rules.Innocence, Rule: rules.PVN, Message: m, OffenderIndex: 0, Evidences: []message.Msg{prop}}
	}
	// another round of the same key and value: another statement
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(answer(f.prevote(0, 1, 5, v))), 25, nil)
	requireIs(t, err, ErrAccusationMatch)
	// the vote of the key: the answer
	_, _, err = ReportFault(f.db, f.p, f.stakers[0].addr, f.report(answer(own)), 25, nil)
	require.NoError(t, err)
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok)
	require.Equal(t, rules.Statement(own), rules.Statement(aggregate))
	require.NotEqual(t, rules.Statement(own), rules.Statement(f.precommit(0, 0, 5, v)), "the code is in the statement")
	require.NotEqual(t, rules.Statement(f.proposal(1, 0, 5, -1, 5)), rules.Statement(f.proposal(1, 0, 5, 0, 5)), "the valid round is in it")
}

// The queue of accusations has a bound: when so many wait, a new one is refused (a block settles maxPromote, so it is a burst).
func TestAccusationQueueIsBounded(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	// the queue holds maxQueued entries: the head and the tail words say so
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 0), hashOfU64(10))
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(10+maxQueued))
	acc, _ := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	requireIs(t, err, ErrAccusationQueue)
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(10+maxQueued-1))
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
}

// A message of a round which the nodes do not keep (above MaxAccusedRound) can not be accused: its accused could not answer.
func TestAccusationOfAHighRoundIsRefused(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: f.prevote(0, MaxAccusedRound+1, 5, hashA), OffenderIndex: 0}
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	requireIs(t, err, ErrAccusationRound)
	acc = &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: f.prevote(0, MaxAccusedRound, 5, hashA), OffenderIndex: 0}
	_, _, err = ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 20, nil)
	require.NoError(t, err)
}

// A proof of a misbehaviour is accepted up to the last block of the evidence window of the term of the key, and not one block later: the
// window is the one of the term of the key, not of the term of the block. The range is not the limit here (125 and 126 blocks old, of 128).
func TestMisbehaviourIsAcceptedUntilTheEndOfTheWindowOfTheKey(t *testing.T) {
	p := faultParams()
	p.UnbondingPeriod = 120
	end := p.EvidenceEnd(0)
	require.Equal(t, uint64(220), end)
	require.Less(t, end+1-95, p.AccountabilityRange, "the range does not bind")
	for _, c := range []struct {
		height uint64
		ok     bool
	}{{end, true}, {end + 1, false}} {
		f := newFaultFixture(t, p)
		RecordCommittee(f.db, p, p.EpochOf(95), f.seals) // the message is of the epoch 4: the chain recorded its committee
		_, _, err := ReportFault(f.db, p, f.reporter.addr, f.report(f.pn(95)), c.height, nil)
		if c.ok {
			require.NoError(t, err, "block %d", c.height)
			require.True(t, Guilty(f.db, f.seals[0]))
		} else {
			requireIs(t, err, ErrFaultWindow)
			require.False(t, Guilty(f.db, f.seals[0]), "block %d", c.height)
		}
	}
}

// The range of the accountability: a message 128 blocks old can be proved, one of 129 can not.
func TestMisbehaviourIsAcceptedUntilTheEndOfTheRange(t *testing.T) {
	p := faultParams() // the unbonding period (1000) is far: only the range decides
	require.Equal(t, uint64(128), p.AccountabilityRange)
	for _, c := range []struct {
		height uint64
		ok     bool
	}{{5 + 128, true}, {5 + 129, false}} {
		f := newFaultFixture(t, p)
		_, _, err := ReportFault(f.db, p, f.reporter.addr, f.report(f.pn(5)), c.height, nil)
		if c.ok {
			require.NoError(t, err, "block %d", c.height)
		} else {
			requireIs(t, err, ErrFaultWindow)
		}
	}
}
