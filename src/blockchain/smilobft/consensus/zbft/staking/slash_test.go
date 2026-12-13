package staking

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// slashParams: seats of 1000, terms of 100 blocks, an equivocation costs 10% of the stake, a missed reveal 0.1%, the reporter gets 10% of
// an equivocation penalty, the guilty are jailed for 2 terms.
var slashParams = &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 10, TermLength: 100, TermFreeze: 20,
	SlashEquivocationBps: 1000, SlashRevealBps: 10, ReporterShareBps: 1000, JailTerms: 2}

// accounting: the balance of the account is bonded + unbonding + burned + pool; the sum of the counters never changes by a penalty.
func sumCounters(db StateDB) int64 {
	return counter(db, cBonded).Int64() + counter(db, cUnbonding).Int64() + counter(db, cBurned).Int64() + counter(db, cPool).Int64()
}

func TestDebtBurnsWholeSeatsThenTheQueue(t *testing.T) {
	db := newMem()
	a := newActor(t, 0)
	require.NoError(t, a.bond(t, db, slashParams, 3))
	total := sumCounters(db)

	// 1000 = one seat: bonded first; 10% of the burned coin of an equivocation goes to the pool
	AddDebt(db, slashParams, a.addr, debtEquivocation, big.NewInt(1000))
	require.Equal(t, uint64(2), Seats(db, a.addr))
	require.Equal(t, int64(2000), counter(db, cBonded).Int64())
	require.Equal(t, int64(900), counter(db, cBurned).Int64())
	require.Equal(t, int64(100), Pool(db).Int64())
	ev, rv := Debts(db, a.addr)
	require.Zero(t, ev.Sign())
	require.Zero(t, rv.Sign())
	require.Equal(t, total, sumCounters(db), "coin is not made or lost")

	// a debt of the reveals is all burned, and less than a seat stays a debt
	AddDebt(db, slashParams, a.addr, debtReveal, big.NewInt(400))
	require.Equal(t, uint64(2), Seats(db, a.addr))
	_, rv = Debts(db, a.addr)
	require.Equal(t, int64(400), rv.Int64())

	// unbond one seat: the queue has it; a debt burns the bonded seat first, then the queue
	require.NoError(t, Unbond(db, slashParams, a.addr, 1, 10))
	AddDebt(db, slashParams, a.addr, debtReveal, big.NewInt(700)) // 1100 = a seat and 100
	require.Equal(t, uint64(0), Seats(db, a.addr), "the bonded seat burned first")
	require.Equal(t, uint64(1), QueuedSeats(db, a.addr))
	_, rv = Debts(db, a.addr)
	require.Equal(t, int64(100), rv.Int64())
	AddDebt(db, slashParams, a.addr, debtEquivocation, big.NewInt(1000)) // no bonded seat: the queue
	require.Equal(t, uint64(0), QueuedSeats(db, a.addr))
	require.Equal(t, uint64(0), ActiveStakers(db))
	require.Equal(t, total, sumCounters(db))
	// nothing left to burn: the debt stays
	AddDebt(db, slashParams, a.addr, debtEquivocation, big.NewInt(5000))
	ev, _ = Debts(db, a.addr)
	require.Equal(t, int64(5000), ev.Int64())
	require.Equal(t, total, sumCounters(db))
	// zero and negative amounts do nothing
	AddDebt(db, slashParams, a.addr, debtReveal, big.NewInt(0))
	AddDebt(db, slashParams, a.addr, debtReveal, big.NewInt(-5))
	_, rv = Debts(db, a.addr)
	require.Equal(t, int64(100), rv.Int64())
}

// bondOthers makes four more stakers with a seat each, so that one can leave and the committee stays one of a BFT chain.
func bondOthers(t *testing.T, db StateDB) {
	for i := 1; i <= 4; i++ {
		require.NoError(t, newActor(t, i).bond(t, db, slashParams, 1))
	}
}

func TestClaimPaysWhatIsDueMinusTheDebt(t *testing.T) {
	db := newMem()
	a := newActor(t, 0)
	bondOthers(t, db)
	require.NoError(t, a.bond(t, db, slashParams, 2))
	AddDebt(db, slashParams, a.addr, debtEquivocation, big.NewInt(300)) // less than a seat: stays a debt
	require.Equal(t, uint64(2), Seats(db, a.addr))
	require.NoError(t, Unbond(db, slashParams, a.addr, 2, 10))
	total := sumCounters(db)
	// nothing before the release
	_, _, err := Claim(db, slashParams, a.addr, 50)
	requireIs(t, err, ErrNothingToClaim)
	amount, taken, err := Claim(db, slashParams, a.addr, 10+slashParams.UnbondingPeriod)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
	require.Equal(t, int64(1700), amount.Int64(), "2000 minus the debt of 300")
	ev, _ := Debts(db, a.addr)
	require.Zero(t, ev.Sign())
	require.Equal(t, int64(30), Pool(db).Int64(), "10%% of the burned part of the equivocation debt goes to the pool")
	require.Equal(t, int64(270), counter(db, cBurned).Int64())
	require.Equal(t, total-1700, sumCounters(db), "what is paid left the counters, the rest is burned or in the pool")
}

// termKeySecret is a term key of term 0 with the secret of its BLS key, to sign statements.
func termKeySecret(t *testing.T, p *Params, staker common.Address) (TermKeyInput, blst.SecretKey) {
	sk, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := crypto.PubkeyToAddress(sk.PublicKey)
	bls := bk.PublicKey().Marshal()
	msg := TermKeyMessage(p.ChainID, 0, staker, seal, bls)
	sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
	require.NoError(t, err)
	return TermKeyInput{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}, bk
}

func vote(t *testing.T, bk blst.SecretKey, code uint8, h, r uint64, value common.Hash) Statement {
	in := message.VoteSignatureInput(h, r, code, value)
	return Statement{Code: code, Height: h, Round: r, Value: value, Sig: bk.Sign(in[:]).Marshal()}
}

func proposal(t *testing.T, bk blst.SecretKey, h, r, vr uint64, vrNil bool, value common.Hash, vrfKey, vrfProof []byte) Statement {
	in := message.ProposalSignatureInput(r, h, vr, vrNil, value, vrfKey, vrfProof)
	return Statement{Code: message.ProposalCode, Height: h, Round: r, ValidRound: vr, ValidNil: vrNil, Value: value, VRFKey: vrfKey, VRFProof: vrfProof, Sig: bk.Sign(in[:]).Marshal()}
}

type evFixture struct {
	db     *memState
	staker actor
	seal   common.Address
	bk     blst.SecretKey
}

func newEvFixture(t *testing.T) *evFixture {
	db := newMem()
	a := newActor(t, 0)
	bondOthers(t, db)
	require.NoError(t, a.bond(t, db, slashParams, 3))
	in, bk := termKeySecret(t, slashParams, a.addr)
	require.NoError(t, InitGenesisTermKeys(db, slashParams, a.addr, []TermKeyInput{in}))
	return &evFixture{db: db, staker: a, seal: in.Seal, bk: bk}
}

var (
	hashA = common.Hash{0xaa}
	hashB = common.Hash{0xbb}
)

func TestReportEquivocationPunishes(t *testing.T) {
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	ev := &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 5, 1, hashB)}
	// the evidence goes through the wire encoding
	raw, err := EncodeEvidence(ev)
	require.NoError(t, err)
	back, err := DecodeEvidence(raw)
	require.NoError(t, err)

	total := sumCounters(f.db)
	penalty, err := ReportEquivocation(f.db, slashParams, reporter, back, 10)
	require.NoError(t, err)
	require.Equal(t, int64(300), penalty.Int64(), "10%% of the 3 seats of 1000")
	e, _ := Debts(f.db, f.staker.addr)
	require.Equal(t, int64(300), e.Int64(), "less than a seat: a debt")
	require.True(t, Guilty(f.db, f.seal))
	require.Equal(t, uint64(2), JailedUntil(f.db, f.staker.addr), "term 0 + 2 terms")
	require.True(t, Jailed(f.db, f.staker.addr, 0))
	require.True(t, Jailed(f.db, f.staker.addr, 1))
	require.False(t, Jailed(f.db, f.staker.addr, 2))
	require.Equal(t, int64(30), Credit(f.db, reporter).Int64(), "10%% of the penalty")
	require.Equal(t, total, sumCounters(f.db))
	// the same key is not punished twice, with the same or other evidence
	_, err = ReportEquivocation(f.db, slashParams, reporter, back, 11)
	requireIs(t, err, ErrAlreadyGuilty)
	other := &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrecommitCode, 6, 0, hashA), B: vote(t, f.bk, message.PrecommitCode, 6, 0, hashB)}
	_, err = ReportEquivocation(f.db, slashParams, reporter, other, 11)
	requireIs(t, err, ErrAlreadyGuilty)

	// the reporter claims its reward once the penalty is burned: here the pool is empty (the debt is not burned yet)
	_, _, err = Claim(f.db, slashParams, reporter, 20)
	requireIs(t, err, ErrNothingToClaim)
	// the staker unbonds and claims: the debt is burned out of its coin, the pool is filled, the reporter is paid
	require.NoError(t, Unbond(f.db, slashParams, f.staker.addr, 3, 12))
	_, _, err = Claim(f.db, slashParams, f.staker.addr, slashParams.EvidenceEnd(0)+1) // the stake is locked until the evidence window of its key (term 0) closes
	require.NoError(t, err)
	require.Equal(t, int64(30), Pool(f.db).Int64())
	paid, taken, err := Claim(f.db, slashParams, reporter, 20)
	require.NoError(t, err)
	require.Zero(t, taken)
	require.Equal(t, int64(30), paid.Int64())
	require.Zero(t, Credit(f.db, reporter).Sign())
	require.Zero(t, Pool(f.db).Sign())
	_, _, err = Claim(f.db, slashParams, reporter, 21)
	requireIs(t, err, ErrNothingToClaim)
}

func TestReportEquivocationKinds(t *testing.T) {
	// every kind of statement is checked against the signature input of the real message
	f := newEvFixture(t)
	keys := []Statement{
		vote(t, f.bk, message.PrevoteCode, 5, 1, hashA),
		vote(t, f.bk, message.PrecommitCode, 5, 1, hashA),
		proposal(t, f.bk, 5, 1, 0, true, hashA, nil, nil),
	}
	for _, s := range keys {
		in, err := s.signatureInput()
		require.NoError(t, err)
		pub, _ := blst.PublicKeyFromBytes(f.bk.PublicKey().Marshal())
		sig, _ := blst.SignatureFromBytes(s.Sig)
		require.True(t, sig.Verify(pub, in[:], false))
	}
	bkey, _ := crypto.GenerateKey()
	vrfKey := crypto.CompressPubkey(&bkey.PublicKey)
	proof := make([]byte, message.VRFProofSize)
	proof[0] = 2
	cases := map[string]*Equivocation{
		"two prevotes":                   {Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 5, 1, hashB)},
		"a prevote for nil and a block":  {Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 5, 1, common.Hash{})},
		"two precommits":                 {Seal: f.seal, A: vote(t, f.bk, message.PrecommitCode, 7, 3, hashA), B: vote(t, f.bk, message.PrecommitCode, 7, 3, hashB)},
		"two proposals":                  {Seal: f.seal, A: proposal(t, f.bk, 5, 2, 0, true, hashA, nil, nil), B: proposal(t, f.bk, 5, 2, 0, true, hashB, nil, nil)},
		"a proposal and its valid round": {Seal: f.seal, A: proposal(t, f.bk, 5, 2, 0, true, hashA, nil, nil), B: proposal(t, f.bk, 5, 2, 1, false, hashA, nil, nil)},
		"two proposals of the lottery":   {Seal: f.seal, A: proposal(t, f.bk, 5, 2, 0, true, hashA, vrfKey, proof), B: proposal(t, f.bk, 5, 2, 0, true, hashB, vrfKey, proof)},
	}
	for name, ev := range cases {
		_, err := CheckEvidence(f.db, slashParams, ev, 10)
		require.NoError(t, err, name)
	}
	// and the signature input of a statement is the one of the message of the node
	bls, err := blst.RandKey()
	require.NoError(t, err)
	member := &types.CommitteeMember{Address: common.Address{1}, ConsensusKey: bls.PublicKey(), ConsensusKeyBytes: bls.PublicKey().Marshal(), VotingPower: common.Big1}
	signer := func(h common.Hash) blst.Signature { return bls.Sign(h[:]) }
	pv := message.NewPrevote(3, 9, hashA, signer, member, 4)
	st := Statement{Code: message.PrevoteCode, Height: 9, Round: 3, Value: hashA}
	in, err := st.signatureInput()
	require.NoError(t, err)
	require.Equal(t, pv.SignatureInput(), in, "a prevote of the node")
	pc := message.NewPrecommit(3, 9, hashB, signer, member, 4)
	st = Statement{Code: message.PrecommitCode, Height: 9, Round: 3, Value: hashB}
	in, _ = st.signatureInput()
	require.Equal(t, pc.SignatureInput(), in, "a precommit of the node")
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(9)})
	pp := message.NewProposeVRF(3, 9, 1, block, signer, member, vrfKey, proof)
	st = Statement{Code: message.ProposalCode, Height: 9, Round: 3, ValidRound: 1, Value: block.Hash(), VRFKey: vrfKey, VRFProof: proof}
	in, _ = st.signatureInput()
	require.Equal(t, pp.SignatureInput(), in, "a proposal with a lottery proof")
	pn := message.NewPropose(3, 9, -1, block, signer, member)
	st = Statement{Code: message.ProposalCode, Height: 9, Round: 3, ValidNil: true, Value: block.Hash()}
	in, _ = st.signatureInput()
	require.Equal(t, pn.SignatureInput(), in, "a proposal with no valid round")
}

func TestReportEquivocationRefusals(t *testing.T) {
	f := newEvFixture(t)
	rep := common.Address{0xee}
	good := func() *Equivocation {
		return &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 5, 1, hashB)}
	}
	other, otherBK := termKeySecret(t, slashParams, common.Address{9})
	_ = other
	mut := func(f func(e *Equivocation)) *Equivocation { e := good(); f(e); return e }
	for name, tc := range map[string]struct {
		ev     *Equivocation
		height uint64
		want   error
	}{
		"the same statement":      {mut(func(e *Equivocation) { e.B = e.A }), 10, ErrSameStatement},
		"another round":           {mut(func(e *Equivocation) { e.B = vote(t, f.bk, message.PrevoteCode, 5, 2, hashB) }), 10, ErrEvidenceInvalid},
		"another height":          {mut(func(e *Equivocation) { e.B = vote(t, f.bk, message.PrevoteCode, 6, 1, hashB) }), 10, ErrEvidenceInvalid},
		"another code":            {mut(func(e *Equivocation) { e.B = vote(t, f.bk, message.PrecommitCode, 5, 1, hashB) }), 10, ErrEvidenceInvalid},
		"height zero":             {mut(func(e *Equivocation) { e.A.Height, e.B.Height = 0, 0 }), 10, ErrEvidenceInvalid},
		"unknown seal":            {mut(func(e *Equivocation) { e.Seal = common.Address{7} }), 10, ErrUnknownSeal},
		"signed by another key":   {mut(func(e *Equivocation) { e.B = vote(t, otherBK, message.PrevoteCode, 5, 1, hashB) }), 10, ErrEvidenceSig},
		"a value changed":         {mut(func(e *Equivocation) { e.B.Value = common.Hash{0xcc} }), 10, ErrEvidenceSig},
		"a zero signature":        {mut(func(e *Equivocation) { e.B.Sig = make([]byte, 96) }), 10, ErrEvidenceSig},
		"a short signature":       {mut(func(e *Equivocation) { e.B.Sig = e.B.Sig[:90] }), 10, ErrEvidenceSig},
		"not made yet":            {good(), 5, ErrEvidenceWindow},
		"too old":                 {good(), 5 + slashParams.UnbondingPeriod + 1, ErrEvidenceWindow},
		"the term of the key":     {&Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 150, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 150, 1, hashB)}, 160, ErrEvidenceTerm},
		"unknown code":            {mut(func(e *Equivocation) { e.A.Code, e.B.Code = 9, 9 }), 10, ErrEvidenceInvalid},
		"vote with a lottery key": {mut(func(e *Equivocation) { e.A.VRFKey = []byte{1} }), 10, ErrEvidenceInvalid},
		"vote with a valid round": {mut(func(e *Equivocation) { e.A.ValidRound = 3 }), 10, ErrEvidenceInvalid},
		"half a lottery proof":    {&Equivocation{Seal: f.seal, A: Statement{Code: message.ProposalCode, Height: 5, Round: 1, VRFKey: []byte{1}}, B: Statement{Code: message.ProposalCode, Height: 5, Round: 1}}, 10, ErrEvidenceInvalid},
		"a nil valid round and 1": {&Equivocation{Seal: f.seal, A: Statement{Code: message.ProposalCode, Height: 5, Round: 1, ValidNil: true, ValidRound: 1}, B: Statement{Code: message.ProposalCode, Height: 5, Round: 1}}, 10, ErrEvidenceInvalid},
	} {
		_, err := ReportEquivocation(f.db, slashParams, rep, tc.ev, tc.height)
		requireIs(t, err, tc.want)
		require.False(t, Guilty(f.db, f.seal), name)
		e, _ := Debts(f.db, f.staker.addr)
		require.Zero(t, e.Sign(), name)
	}
	// the height of a recovery fork: the old committee and the committee of the fork both signed there, so neither is evidence
	recovery := *slashParams
	recovery.RecoveryBlocks = []uint64{5}
	_, err0 := ReportEquivocation(f.db, &recovery, rep, good(), 10)
	requireIs(t, err0, ErrEvidenceRecovery)
	require.False(t, Guilty(f.db, f.seal))
	// a chain without terms has no evidence
	noTerms := *slashParams
	noTerms.TermLength = 0
	_, err := ReportEquivocation(f.db, &noTerms, rep, good(), 10)
	requireIs(t, err, ErrTermLength)
	// too big or not rlp
	_, err = DecodeEvidence(make([]byte, MaxEvidenceSize+1))
	requireIs(t, err, ErrEvidenceInvalid)
	_, err = DecodeEvidence([]byte{0xff, 0x01})
	requireIs(t, err, ErrEvidenceInvalid)
	raw, _ := EncodeEvidence(good())
	_, err = DecodeEvidence(append(raw, 0))
	requireIs(t, err, ErrEvidenceInvalid)
}

// The staker can be out of the committee: the jail has an end, and a later jail does not shorten an earlier one.
func TestJailOnlyGrows(t *testing.T) {
	db := newMem()
	s := common.Address{1}
	require.False(t, Jailed(db, s, 0))
	jail(db, s, 5)
	jail(db, s, 3)
	require.Equal(t, uint64(5), JailedUntil(db, s))
	jail(db, s, 9)
	require.Equal(t, uint64(9), JailedUntil(db, s))
	require.True(t, Jailed(db, s, 8))
	require.False(t, Jailed(db, s, 9))
}

// A key of a term pays for the other guilty keys of the term, in whichever order they are reported: with N keys each staker owes
// SlashEquivocationBps + (N-1) * SlashCorrelationBps of its stake (a top-up for each key reported after it), and never more than its stake.
func TestEquivocationCostsMoreForEachGuiltyKeyOfTheTerm(t *testing.T) {
	p := *slashParams
	p.SlashCorrelationBps = 500 // 5% more for each other key
	run := func(order []int) (debts []int64, totals []int64) {
		db := newMem()
		bondOthers(t, db)
		type guilty struct {
			a    actor
			seal common.Address
			bk   blst.SecretKey
		}
		var gs []guilty
		for i := 0; i < 4; i++ {
			a := newActor(t, 10+i)
			require.NoError(t, a.bond(t, db, &p, 3)) // 3000 each
			in, bk := termKeySecret(t, &p, a.addr)
			require.NoError(t, InitGenesisTermKeys(db, &p, a.addr, []TermKeyInput{in}))
			gs = append(gs, guilty{a, in.Seal, bk})
		}
		reporter := common.Address{0xee}
		for k, i := range order {
			g := gs[i]
			require.Equal(t, uint64(k), GuiltyInTerm(db, 0))
			ev := &Equivocation{Seal: g.seal, A: vote(t, g.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, g.bk, message.PrevoteCode, 5, 1, hashB)}
			total, err := ReportEquivocation(db, &p, reporter, ev, 10)
			require.NoError(t, err)
			totals = append(totals, total.Int64())
		}
		require.Equal(t, uint64(4), GuiltyInTerm(db, 0))
		require.Equal(t, uint64(0), GuiltyInTerm(db, 1), "the count is of the term")
		for _, g := range gs {
			e, _ := Debts(db, g.a.addr)
			debts = append(debts, e.Int64())
		}
		// a refused evidence (the key was guilty before) does not count
		ev := &Equivocation{Seal: gs[0].seal, A: vote(t, gs[0].bk, message.PrevoteCode, 6, 1, hashA), B: vote(t, gs[0].bk, message.PrevoteCode, 6, 1, hashB)}
		_, err := ReportEquivocation(db, &p, reporter, ev, 11)
		requireIs(t, err, ErrAlreadyGuilty)
		require.Equal(t, uint64(4), GuiltyInTerm(db, 0))
		return
	}
	// 10% + 3 * 5% of 3000 = 750 for each, in the order of the reports and in the other order
	forward, totals := run([]int{0, 1, 2, 3})
	require.Equal(t, []int64{750, 750, 750, 750}, forward)
	// the report of the k-th key returns its penalty and the top-ups of the k-1 before it: 300, 300+150+150... (10%+5%(k-1) of 3000 and 150 each)
	require.Equal(t, []int64{300, 450 + 150, 600 + 300, 750 + 450}, totals)
	backward, _ := run([]int{3, 2, 1, 0})
	require.Equal(t, forward, backward, "the price of a key does not depend on the order of the reports")
	shuffled, _ := run([]int{2, 0, 3, 1})
	require.Equal(t, forward, shuffled)

	// at most the whole stake: with a correlation which would pass 100% the debt of a staker is its stake
	q := p
	q.SlashCorrelationBps = 10000
	db2 := newMem()
	bondOthers(t, db2)
	var stakers []actor
	for i := 0; i < 3; i++ {
		a := newActor(t, 20+i)
		require.NoError(t, a.bond(t, db2, &q, 3))
		in, bk := termKeySecret(t, &q, a.addr)
		require.NoError(t, InitGenesisTermKeys(db2, &q, a.addr, []TermKeyInput{in}))
		e := &Equivocation{Seal: in.Seal, A: vote(t, bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, bk, message.PrevoteCode, 5, 1, hashB)}
		_, err := ReportEquivocation(db2, &q, common.Address{0xee}, e, 10)
		require.NoError(t, err)
		stakers = append(stakers, a)
	}
	for i, a := range stakers {
		e, _ := Debts(db2, a.addr)
		// settle burns whole seats: what is left of the stake at most (3 seats of 1000)
		require.LessOrEqual(t, e.Int64(), int64(3000), "staker %d", i)
	}
}

// With seats which burn between the reports (the penalty is more than one seat) the price of each key is still the same in any order of
// the reports: 8 stakers of 3 seats, 5% more for each other guilty key, so each owes 10% + 7 * 5% = 45% of 3000 = 1350 in the end.
func TestCorrelatedPenaltyDoesNotDependOnTheOrderWhenSeatsBurn(t *testing.T) {
	p := *slashParams
	p.SlashCorrelationBps = 500
	run := func(order []int) []int64 {
		db := newMem()
		bondOthers(t, db)
		type guilty struct {
			a    actor
			seal common.Address
			bk   blst.SecretKey
		}
		var gs []guilty
		for i := 0; i < 8; i++ {
			a := newActor(t, 30+i)
			require.NoError(t, a.bond(t, db, &p, 3))
			in, bk := termKeySecret(t, &p, a.addr)
			require.NoError(t, InitGenesisTermKeys(db, &p, a.addr, []TermKeyInput{in}))
			gs = append(gs, guilty{a, in.Seal, bk})
		}
		for _, i := range order {
			g := gs[i]
			ev := &Equivocation{Seal: g.seal, A: vote(t, g.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, g.bk, message.PrevoteCode, 5, 1, hashB)}
			total, err := ReportEquivocation(db, &p, common.Address{0xee}, ev, 10)
			require.NoError(t, err)
			require.Greater(t, total.Sign(), 0, "a report never returns a negative amount")
		}
		var owed []int64
		for _, g := range gs {
			e, _ := Debts(db, g.a.addr)
			burned := 3000 - int64(Seats(db, g.a.addr)+QueuedSeats(db, g.a.addr))*1000
			owed = append(owed, burned+e.Int64())
		}
		return owed
	}
	forward := run([]int{0, 1, 2, 3, 4, 5, 6, 7})
	for _, o := range forward {
		require.Equal(t, int64(1350), o)
	}
	require.Equal(t, forward, run([]int{7, 6, 5, 4, 3, 2, 1, 0}))
	require.Equal(t, forward, run([]int{3, 7, 0, 5, 1, 6, 2, 4}))
}

// A staker with several guilty keys, more keys than the work of a report allows for and a debt above the stake do not make a report
// return a negative amount, and every key after the limit costs the same as the last one which is counted.
func TestCorrelatedPenaltyLimitsAndNeverNegative(t *testing.T) {
	p := *slashParams
	p.SlashCorrelationBps = 100
	db := newMem()
	bondOthers(t, db)
	a := newActor(t, 60)
	require.NoError(t, a.bond(t, db, &p, 14))
	var keys []TermKeyInput
	var secrets []blst.SecretKey
	for i := 0; i < 14; i++ {
		in, bk := termKeySecret(t, &p, a.addr)
		keys = append(keys, in)
		secrets = append(secrets, bk)
	}
	require.NoError(t, InitGenesisTermKeys(db, &p, a.addr, keys))
	for _, i := range rand.New(rand.NewSource(7)).Perm(len(keys)) {
		ev := &Equivocation{Seal: keys[i].Seal, A: vote(t, secrets[i], message.PrevoteCode, 5, 1, hashA), B: vote(t, secrets[i], message.PrevoteCode, 5, 1, hashB)}
		total, err := ReportEquivocation(db, &p, common.Address{0xee}, ev, 10)
		require.NoError(t, err)
		require.GreaterOrEqual(t, total.Sign(), 0, "key %d", i)
	}
	e, _ := Debts(db, a.addr)
	require.GreaterOrEqual(t, e.Sign(), 0)
}

func TestCapToRoom(t *testing.T) {
	b := big.NewInt
	require.Equal(t, int64(30), capToRoom(b(30), b(100), b(0)).Int64())
	require.Equal(t, int64(40), capToRoom(b(50), b(100), b(60)).Int64(), "at most what is left of the stake")
	require.Equal(t, int64(0), capToRoom(b(50), b(100), b(100)).Int64())
	require.Equal(t, int64(0), capToRoom(b(50), b(100), b(160)).Int64(), "a debt above the stake leaves no room, never a negative amount")
	require.Equal(t, int64(0), capToRoom(b(50), b(0), b(7)).Int64())
}
