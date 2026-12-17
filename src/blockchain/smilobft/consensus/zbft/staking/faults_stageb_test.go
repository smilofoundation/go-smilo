package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The rules of the paper on a stage B chain: operation 0x16 (faults_stageb.go).

const (
	sbBond   = 50
	sbReward = 10
	sbPool   = 1000
)

func faultParamsB() *Params {
	p := sbParams()
	p.EpochPeriod = 20
	p.UnbondingPeriod = 1000
	p.SlashRuleBps = 2000
	p.InnocenceWindow = 30
	p.AccountabilityRange = 128
	p.AccountabilityDelta = 5
	p.StageBConfig.ReportBond = big.NewInt(sbBond)
	p.StageBConfig.ReportReward = big.NewInt(sbReward)
	return p
}

// newFaultFixtureB is the committee of four keys with no staker (anonymous keys of the term 0), a pool of the term of sbPool coin, the
// committee of the epoch 0 recorded.
func newFaultFixtureB(t *testing.T, p *Params) *faultFixture {
	f := &faultFixture{t: t, db: newMem(), p: p}
	Init(f.db)
	for i := 0; i < 4; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		seal := crypto.PubkeyToAddress(nk.PublicKey)
		addAnonKey(f.db, 0, seal, bk.PublicKey().Marshal())
		f.bks = append(f.bks, bk)
		f.seals = append(f.seals, seal)
	}
	f.reporter = newActor(t, 9) // an account: it holds no stake
	AddToRewardPool(f.db, p, 5, big.NewInt(sbPool))
	RecordCommittee(f.db, p, 0, f.seals)
	c, err := committeeOf(f.db, p, f.seals, 0)
	require.NoError(t, err)
	f.committee = c
	return f
}

// owedB is the coin of the account which the counters of the rules hold: the pools of the terms and the bonds.
func owedB(db StateDB) int64 { return counter(db, cRewards).Int64() + counter(db, cBonds).Int64() }

func (f *faultFixture) reportB(proof *rules.Proof, value int64, height uint64) (*big.Int, error) {
	res, err := ReportFaultB(f.db, f.p, f.reporter.addr, big.NewInt(value), f.report(proof), height, nil, nil)
	if err != nil {
		return nil, err
	}
	require.Equal(f.t, res.Guilty, proofTypeOf(proof) == rules.Misbehaviour, "only a proof of misbehaviour is a verdict")
	return res.Reward, nil
}

func proofTypeOf(p *rules.Proof) rules.EventType { return p.Type }

func TestFaultBMisbehaviourMarksTheRateAndPaysTheReward(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	before := owedB(f.db)
	reward, err := f.reportB(f.pn(5), 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(sbReward), reward.Int64())
	rate, ok := GuiltyRate(f.db, f.seals[0])
	require.True(t, ok)
	require.Equal(t, uint64(2000), rate, "slash-rule-bps, the base of the rules")
	require.Equal(t, int64(sbPool-sbReward), RewardPool(f.db, 0).Int64())
	require.Equal(t, before-sbReward, owedB(f.db), "the reward left the pools, and nothing else moved")
	require.Equal(t, uint64(1), GuiltyInTerm(f.db, 0))
	_, ok = GuiltyRate(f.db, f.seals[1])
	require.False(t, ok)

	// one verdict for a key: the same proof, another, and the equivocation of the same key
	_, err = f.reportB(f.pn(6), 0, 11)
	requireIs(t, err, ErrAlreadyGuilty)
	bk := f.bks[0]
	ev := &Equivocation{Seal: f.seals[0], A: vote(t, bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, bk, message.PrevoteCode, 5, 1, hashB)}
	_, _, err = ReportEquivocationB(f.db, f.p, f.reporter.addr, ev, 12)
	requireIs(t, err, ErrAlreadyGuilty)

	// the second key of the term pays the correlation of the first, and the verdict is the rate the settlement reads
	proof := f.pn(5)
	proof.Message = f.proposal(1, 1, 5, -1, 5)
	proof.OffenderIndex = 1
	proof.Evidences = []message.Msg{f.precommit(1, 0, 5, hashA)}
	_, err = f.reportB(proof, 0, 13)
	require.NoError(t, err)
	rate, ok = GuiltyRate(f.db, f.seals[1])
	require.True(t, ok)
	require.Equal(t, uint64(2100), rate)
	require.Equal(t, uint64(2), GuiltyInTerm(f.db, 0))
}

func TestFaultBValueIsTheBondOfAnAccusationAndNothingElse(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	for _, v := range []int64{0, 1, sbBond - 1, sbBond + 1, 2 * sbBond} {
		acc, _ := f.po(5)
		_, err := f.reportB(acc, v, 20)
		requireIs(t, err, ErrBondValue)
	}
	require.Equal(t, int64(0), counter(f.db, cBonds).Int64())
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok, "nothing was recorded")
	for _, v := range []int64{1, sbBond} {
		_, err := f.reportB(f.pn(5), v, 20)
		requireIs(t, err, ErrBondValue)
	}
	require.False(t, Guilty(f.db, f.seals[0]))
	acc, prop := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	for _, v := range []int64{1, sbBond} {
		_, err = f.reportB(f.innocencePO(prop, 5, 3), v, 21)
		requireIs(t, err, ErrBondValue)
	}
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok, "an innocence proof with coin is refused whole")
}

func TestFaultBAccusationUnansweredPaysTheBondBackWithTheReward(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	before := owedB(f.db)
	acc, _ := f.po(5)
	reward, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	require.Zero(t, reward.Sign(), "an accusation pays nothing yet")
	require.Equal(t, int64(sbBond), counter(f.db, cBonds).Int64())
	require.Equal(t, before+sbBond, owedB(f.db), "the bond came in with the call")
	a, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.True(t, ok)
	require.Equal(t, f.reporter.addr, a.Reporter)
	require.False(t, Guilty(f.db, f.seals[0]))

	// one accusation for a key at a time: the second is refused before it takes a bond
	again, _ := f.po(6)
	_, err = f.reportB(again, sbBond, 21)
	requireIs(t, err, ErrAccusationOpen)
	require.Equal(t, int64(sbBond), counter(f.db, cBonds).Int64())

	// nothing before the window ends
	require.Empty(t, ProcessAccusations(f.db, f.p, 49))
	require.False(t, Guilty(f.db, f.seals[0]))
	pay := ProcessAccusations(f.db, f.p, 50)
	require.Len(t, pay, 1)
	require.Equal(t, f.reporter.addr, pay[0].To)
	require.Equal(t, int64(sbBond+sbReward), pay[0].Amount.Int64(), "the bond and the reward")
	rate, ok := GuiltyRate(f.db, f.seals[0])
	require.True(t, ok)
	require.Equal(t, uint64(2000), rate)
	require.Zero(t, counter(f.db, cBonds).Sign())
	require.Equal(t, int64(sbPool-sbReward), RewardPool(f.db, 0).Int64())
	require.Equal(t, before-sbReward, owedB(f.db), "what the account owes fell by what left it, the reward; the bond left with it too")
	_, ok = OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok)

	// once
	require.Empty(t, ProcessAccusations(f.db, f.p, 51))
	require.Empty(t, ProcessAccusations(f.db, f.p, 500))
}

func TestFaultBAccusationAnsweredLocksTheBondInThePoolOfTheTerm(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	before := owedB(f.db)
	acc, prop := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	reward, err := f.reportB(f.innocencePO(prop, 5, 3), 0, 25)
	require.NoError(t, err)
	require.Zero(t, reward.Sign())
	require.Zero(t, counter(f.db, cBonds).Sign())
	require.Equal(t, int64(sbPool+sbBond), RewardPool(f.db, 0).Int64(), "the bond is a gift to the keys of the term")
	require.Equal(t, int64(sbPool+sbBond), counter(f.db, cRewards).Int64())
	require.Equal(t, before+sbBond, owedB(f.db))
	_, ok := OpenAccusation(f.db, f.p, f.seals[0])
	require.False(t, ok)
	require.False(t, Guilty(f.db, f.seals[0]))

	// the entry of the queue is skipped: no payout, no verdict, no change
	snap := owedB(f.db)
	require.Empty(t, ProcessAccusations(f.db, f.p, 50))
	require.False(t, Guilty(f.db, f.seals[0]))
	require.Equal(t, snap, owedB(f.db))

	// and nothing to answer now
	_, err = f.reportB(f.innocencePO(prop, 5, 3), 0, 26)
	requireIs(t, err, ErrNoAccusation)
}

func TestFaultBInnocenceAfterTheWindowIsRefusedAndTheBondIsReturned(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, prop := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	_, err = f.reportB(f.innocencePO(prop, 5, 3), 0, 51)
	requireIs(t, err, ErrAccusationLate)
	require.Equal(t, int64(sbBond), counter(f.db, cBonds).Int64(), "nothing moved")
	// the last block of the window is the 50: the edge is accepted
	_, err = f.reportB(f.innocencePO(prop, 5, 3), 0, 50)
	require.NoError(t, err)
}

func TestFaultBAnAccusedKeyGuiltyMeanwhileOnlyReturnsTheBond(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, _ := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	_, err = f.reportB(f.pn(5), 0, 25)
	require.NoError(t, err)
	pool := RewardPool(f.db, 0).Int64()
	owed := owedB(f.db)
	pay := ProcessAccusations(f.db, f.p, 50)
	require.Len(t, pay, 1)
	require.Equal(t, int64(sbBond), pay[0].Amount.Int64(), "the bond and no reward: the key was punished by the other proof")
	require.Equal(t, pool, RewardPool(f.db, 0).Int64())
	require.Equal(t, owed-sbBond, owedB(f.db))
	require.Equal(t, uint64(1), GuiltyInTerm(f.db, 0), "one verdict")
	rate, _ := GuiltyRate(f.db, f.seals[0])
	require.Equal(t, uint64(2000), rate)
}

func TestFaultBTheRewardIsAsMuchAsThePoolHolds(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	setRewardPool(f.db, 0, big.NewInt(4))
	setCounter(f.db, cRewards, big.NewInt(4))
	acc, _ := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	pay := ProcessAccusations(f.db, f.p, 50)
	require.Equal(t, int64(sbBond+4), pay[0].Amount.Int64())
	require.Zero(t, RewardPool(f.db, 0).Sign())
	require.Zero(t, counter(f.db, cRewards).Sign())
}

func TestFaultBTheStateChecksComeBeforeTheSignatures(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	_, err := f.reportB(f.pn(5), 0, 10)
	require.NoError(t, err) // key 0 is guilty
	// an accusation of key 0 whose signature is the one of key 1: refused for what the chain knows, before a pairing
	prop := f.proposal(1, 1, 5, 0, 5)
	forged := message.NewPropose(1, 5, 0, types.NewBlockWithHeader(&types.Header{Number: big.NewInt(5)}), f.signer(1), f.member(0)).ToLight()
	_ = prop
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PO, Message: forged, OffenderIndex: 0}
	_, err = f.reportB(acc, sbBond, 20)
	requireIs(t, err, ErrAlreadyGuilty)
	// an honest key with the same forged message: the signature is what fails
	acc.OffenderIndex = 2
	_, err = f.reportB(acc, sbBond, 20)
	requireIs(t, err, ErrFaultInvalid)
	require.Zero(t, counter(f.db, cBonds).Sign())
}

func TestFaultBWindowsOfAnAccusationAndOfAProof(t *testing.T) {
	p := faultParamsB()
	p.UnbondingPeriod = 190
	p.AccountabilityRange = 256
	f := newFaultFixtureB(t, p)
	end := p.EvidenceEnd(0)
	require.Equal(t, uint64(290), end)
	// the record of the key is deleted by the settlement after the end: an accusation is taken while its window and the batch of the block which settles it fit
	last := end - p.InnocenceWindow - maxPromote
	acc, _ := f.po(5)
	_, err := f.reportB(acc, sbBond, last+1)
	requireIs(t, err, ErrFaultWindow)
	_, err = f.reportB(acc, sbBond, last)
	require.NoError(t, err)

	// a proof of misbehaviour is taken until the end of the window, and not a block after
	g := newFaultFixtureB(t, p)
	RecordCommittee(g.db, p, p.EpochOf(95), g.seals) // a message of the block 95 is of the last epoch of the term, in range of the end
	_, err = g.reportB(g.pn(95), 0, end+1)
	requireIs(t, err, ErrFaultWindow)
	_, err = g.reportB(g.pn(95), 0, end)
	require.NoError(t, err)
}

func TestFaultBNeedsAStageBChainWithTheRulesOn(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	a := *f.p
	a.StageB = false
	_, err := ReportFaultB(f.db, &a, f.reporter.addr, new(big.Int), f.report(f.pn(5)), 10, nil, nil)
	requireIs(t, err, ErrNoStageB)
	off := *f.p
	off.SlashRuleBps = 0
	_, err = ReportFaultB(f.db, &off, f.reporter.addr, new(big.Int), f.report(f.pn(5)), 10, nil, nil)
	requireIs(t, err, ErrRulesOff)
	require.Empty(t, ProcessAccusations(f.db, &off, 100))
}

func TestFaultBAnAccusationQueueFullPaysTheBondsBackInOrder(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	// four accusations of four keys, each by another account, one block apart
	var senders []common.Address
	for i := 0; i < 4; i++ {
		prop := f.proposal(i, 1, 5, 0, 5)
		acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PO, Message: prop, OffenderIndex: i}
		sender := common.Address{0xa0 + byte(i)}
		senders = append(senders, sender)
		_, err := ReportFaultB(f.db, f.p, sender, big.NewInt(sbBond), f.report(acc), 20+uint64(i), nil, nil)
		require.NoError(t, err)
	}
	require.Equal(t, int64(4*sbBond), counter(f.db, cBonds).Int64())
	pay := ProcessAccusations(f.db, f.p, 53)
	require.Len(t, pay, 4)
	for i, py := range pay {
		require.Equal(t, senders[i], py.To, "the order of the blocks which carried them")
	}
	// the rates: 2000 and the correlation of each key reported before it
	for i := 0; i < 4; i++ {
		rate, ok := GuiltyRate(f.db, f.seals[i])
		require.True(t, ok)
		require.Equal(t, uint64(2000+100*i), rate)
	}
	// the pool paid three rewards of 10 and then what is left of it: 1000 is enough for all
	require.Equal(t, int64(sbPool-4*sbReward), RewardPool(f.db, 0).Int64())
	require.Zero(t, counter(f.db, cBonds).Sign())
}

func TestFaultBAccusationQueueIsBounded(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 0), hashOfU64(10))
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(10+maxQueued))
	acc, _ := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	requireIs(t, err, ErrAccusationQueue)
	require.Zero(t, counter(f.db, cBonds).Sign(), "refused: no bond taken")
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(10+maxQueued-1))
	_, err = f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
}

func TestFaultBAccusationOfAHighRoundIsRefused(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: f.prevote(0, MaxAccusedRound+1, 5, hashA), OffenderIndex: 0}
	_, err := f.reportB(acc, sbBond, 20)
	requireIs(t, err, ErrAccusationRound)
	acc = &rules.Proof{Type: rules.Accusation, Rule: rules.PVN, Message: f.prevote(0, MaxAccusedRound, 5, hashA), OffenderIndex: 0}
	_, err = f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
}

func TestFaultBWindowsOfTheMessageAndTheCommittedBlock(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, prop := f.po(5)
	// at least delta (5) blocks old
	_, err := f.reportB(acc, sbBond, 10)
	requireIs(t, err, ErrFaultWindow)
	_, err = f.reportB(acc, sbBond, 11)
	require.NoError(t, err)
	// not older than three quarters of the range (96)
	g := newFaultFixtureB(t, faultParamsB())
	acc, _ = g.po(5)
	_, err = g.reportB(acc, sbBond, 5+97)
	requireIs(t, err, ErrFaultWindow)
	_, err = g.reportB(acc, sbBond, 5+96)
	require.NoError(t, err)
	// the message is of the block which was committed at its height: it is not a fault; another block was committed
	h := newFaultFixtureB(t, faultParamsB())
	acc, prop = h.po(5)
	_, err = ReportFaultB(h.db, h.p, h.reporter.addr, big.NewInt(sbBond), h.report(acc), 30, func(uint64) common.Hash { return prop.Value() }, nil)
	requireIs(t, err, ErrCommitted)
	require.Zero(t, counter(h.db, cBonds).Sign())
	_, err = ReportFaultB(h.db, h.p, h.reporter.addr, big.NewInt(sbBond), h.report(acc), 30, func(uint64) common.Hash { return hashB }, nil)
	require.NoError(t, err)
	// a proof of misbehaviour is not older than the range
	m := newFaultFixtureB(t, faultParamsB())
	_, err = m.reportB(m.pn(5), 0, 5+129)
	requireIs(t, err, ErrFaultWindow)
	_, err = m.reportB(m.pn(5), 0, 5+128)
	require.NoError(t, err)
}

func TestFaultBRecoveryEpochIsRefused(t *testing.T) {
	p := faultParamsB()
	p.RecoveryBlocks = []uint64{18} // the epoch 0 holds a fork
	f := newFaultFixtureB(t, p)
	_, err := f.reportB(f.pn(5), 0, 10)
	requireIs(t, err, ErrFaultRecovery)
}

// An answered accusation leaves its entry in the queue; the same key accused again must not make the old entry pay a second time.
func TestFaultBAnAnsweredEntryDoesNotSettleTheNextAccusationOfTheKey(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, prop := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	_, err = f.reportB(f.innocencePO(prop, 5, 3), 0, 25)
	require.NoError(t, err)
	next, _ := f.po(6)
	_, err = f.reportB(next, sbBond, 40)
	require.NoError(t, err)
	require.Equal(t, int64(sbBond), counter(f.db, cBonds).Int64(), "the bond of the answered accusation is in the pool, the new one is held")
	require.Empty(t, ProcessAccusations(f.db, f.p, 50), "the answered entry is due and pays nothing; the new accusation is due at 70")
	require.Equal(t, int64(sbBond), counter(f.db, cBonds).Int64())
	require.Empty(t, ProcessAccusations(f.db, f.p, 69))
	pay := ProcessAccusations(f.db, f.p, 70)
	require.Len(t, pay, 1)
	require.Equal(t, int64(sbBond+sbReward), pay[0].Amount.Int64())
	require.Zero(t, counter(f.db, cBonds).Sign())
	require.Equal(t, uint64(1), GuiltyInTerm(f.db, 0))
}

// More accusations are due than a block settles: the block settles maxPromote, the next the rest, each bond once, in the order of the queue.
func TestFaultBABacklogIsSettledInBatches(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	const n = maxPromote + 2
	for i := uint64(0); i < n; i++ {
		seal := common.BigToAddress(big.NewInt(int64(0x1000 + i))) // a key with no record: the bond is paid back alone
		a := addrHash(seal)
		f.db.SetState(Address, slot(kAccusation, a, accReport), hashOfU64(20+1))
		f.db.SetState(Address, slot(kAccusation, a, accSender), common.BytesToHash(common.BigToAddress(big.NewInt(int64(0x2000+i))).Bytes()))
		f.db.SetState(Address, slot(kAccusation, a, accQueueAt), hashOfU64(i+1))
		f.db.SetState(Address, slot(kAccQueue, common.Hash{}, i), common.BytesToHash(seal.Bytes()))
	}
	f.db.SetState(Address, slot(kAccMeta, common.Hash{}, 1), hashOfU64(n))
	setCounter(f.db, cBonds, big.NewInt(n*sbBond))
	first := ProcessAccusations(f.db, f.p, 50)
	require.Len(t, first, maxPromote)
	require.Equal(t, int64((n-maxPromote)*sbBond), counter(f.db, cBonds).Int64())
	second := ProcessAccusations(f.db, f.p, 51)
	require.Len(t, second, 2)
	require.Zero(t, counter(f.db, cBonds).Sign())
	all := append(first, second...)
	for i, py := range all {
		require.Equal(t, common.BigToAddress(big.NewInt(int64(0x2000+i))), py.To, "the order of the queue")
		require.Equal(t, int64(sbBond), py.Amount.Int64(), "the bond alone: no key, no verdict, no reward")
	}
	require.Empty(t, ProcessAccusations(f.db, f.p, 52))
}

func TestFaultBTheGasOfTheProofIsTakenAfterTheStateChecks(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, _ := f.po(5)
	rep := f.report(acc)
	var taken []uint64
	spend := func(n uint64) bool { taken = append(taken, n); return true }
	// a state check refuses (a value which is not the bond): nothing is taken
	_, err := ReportFaultB(f.db, f.p, f.reporter.addr, big.NewInt(sbBond+1), rep, 20, nil, spend)
	requireIs(t, err, ErrBondValue)
	require.Empty(t, taken)
	// it passes: the rest of the gas is taken once, before the proof is checked
	_, err = ReportFaultB(f.db, f.p, f.reporter.addr, big.NewInt(sbBond), rep, 20, nil, spend)
	require.NoError(t, err)
	require.Equal(t, []uint64{FaultGas(rep) - FaultGasChecks}, taken)
	// no gas for it: the state is not touched
	g := newFaultFixtureB(t, faultParamsB())
	acc, _ = g.po(5)
	_, err = ReportFaultB(g.db, g.p, g.reporter.addr, big.NewInt(sbBond), g.report(acc), 20, nil, func(uint64) bool { return false })
	requireIs(t, err, ErrFaultGas)
	require.Zero(t, counter(g.db, cBonds).Sign())
	_, open := OpenAccusation(g.db, g.p, g.seals[0])
	require.False(t, open)
}

// The counter of the bonds holds less than the bond (it never does): the payout is the held part and the pools are not touched.
func TestFaultBAPayoutNeverTakesMoreThanTheBondsHold(t *testing.T) {
	f := newFaultFixtureB(t, faultParamsB())
	acc, _ := f.po(5)
	_, err := f.reportB(acc, sbBond, 20)
	require.NoError(t, err)
	setCounter(f.db, cBonds, big.NewInt(sbBond-7))
	pay := ProcessAccusations(f.db, f.p, 50)
	require.Len(t, pay, 1)
	require.LessOrEqual(t, pay[0].Amount.Int64(), int64(sbBond-7)+sbReward)
	require.Zero(t, counter(f.db, cBonds).Sign())
}
