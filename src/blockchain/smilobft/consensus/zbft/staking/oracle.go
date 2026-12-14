package staking

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/params"
)

// The price oracle of the chain (params.ZBFTOracleConfig), the oracle contract of Autonity as native code.
//
//	vote     a staker commits to its prices of the round and reveals those of the round before (operation 0x07, Vote)
//	close    in the last block of a round the block aggregates the reveals of the round (ProcessOracle): per symbol the median by seats,
//	         the reports which differ from it by more than the threshold are outliers and fined, the price is the mean of the others
//	         weighted by confidence and seats
//	read     the price is in the state (Price), by RPC and by operation 0x08
//	reward   a voter earns a score for each report which is not an outlier (confidence x seats); the pool of a term pays the scores
//	         at its settlement (settle.go)
//
// The voter is the staker (not a key of a term: those are anonymous), its weight is its seats: splitting a stake in many stakers gains
// nothing. The weight is the least of the seats it had when it committed and the seats it has when the round closes.

const (
	kOracleVoter     = 38 // staker -> three words, the record of the voter (voter)
	kOracleReport    = 39 // (staker, symbol) -> price << 8 | confidence, the last reveal
	kOracleList      = 40 // (round, i) -> the staker of the i-th vote of the round
	kOracleCount     = 41 // round -> the votes of the round
	kOraclePrice     = 42 // (symbol, ring slot * 2 + j) -> the price (j 0) and round, time, success (j 1) of a closed round
	kOracleHead      = 43 // 0 -> the last closed round
	kOracleScore     = 44 // (term, staker) -> the score of the staker in the term
	kOracleScorers   = 45 // (term, i) -> the i-th staker which has a score in the term
	kOracleScoreMeta = 46 // (term, 0) -> the number of scorers, (term, 1) -> the sum of the scores

	debtOracle = 3 // the fines of the oracle, burned
)

var (
	ErrOracleOff    = errors.New("oracle: the chain has no oracle")
	ErrOracleSeats  = errors.New("oracle: the staker has fewer seats than the oracle asks of a voter")
	ErrOracleJailed = errors.New("oracle: the staker is jailed")
	ErrOracleVoted  = errors.New("oracle: the staker voted in this round")
	ErrOracleFull   = errors.New("oracle: the round has all its voters")
	ErrOracleInput  = errors.New("oracle: the vote is not well formed")
	ErrOracleReport = errors.New("oracle: a revealed price or confidence is out of range")
	ErrOracleSymbol = errors.New("oracle: no such symbol")
)

// MaxOraclePrice bounds a price (120 bits).
var maxOraclePrice = new(big.Int).Lsh(big.NewInt(1), 120)

// Report is a price with the confidence of the voter in it (1 to 100).
type Report struct {
	Price      *big.Int
	Confidence uint8
}

// OracleOn says whether the chain has an oracle.
func (p *Params) OracleOn() bool { return p.Oracle != nil && len(p.Oracle.Symbols) > 0 }

// oracleScoring says whether the scores of the voters are kept (they are paid at the settlement of the term).
func (p *Params) oracleScoring() bool { return p.OracleOn() && p.Oracle.ShareBps > 0 && p.MeasureOn() }

// OracleRound is the round of a block: the blocks 1 to VotePeriod are the round 1. The round closes in its last block.
func (p *Params) OracleRound(height uint64) uint64 {
	if height == 0 || !p.OracleOn() {
		return 0
	}
	return (height-1)/p.Oracle.VotePeriod + 1
}

// OracleCloses says whether the block closes a round.
func (p *Params) OracleCloses(height uint64) bool {
	return p.OracleOn() && height > 0 && height%p.Oracle.VotePeriod == 0
}

// voter is the record of a voter: three words.
type voter struct {
	Round       uint64      // the last round it voted in
	CommitSeats uint64      // its seats when it made the last commit
	RevealSeats uint64      // its seats when it made the commit which its last reveal opened
	Missed      uint64      // the reveals it missed in the window
	Commit      common.Hash // the last commit
	Window      uint64      // the window of the count of missed reveals
	ReportRound uint64      // the round of the reports in its slots (0: none)
}

func readVoter(db StateDB, staker common.Address) voter {
	w0 := db.GetState(Address, slot(kOracleVoter, addrHash(staker), 0))
	w2 := db.GetState(Address, slot(kOracleVoter, addrHash(staker), 2))
	return voter{
		Round: binary.BigEndian.Uint64(w0[0:8]), CommitSeats: binary.BigEndian.Uint64(w0[8:16]),
		RevealSeats: binary.BigEndian.Uint64(w0[16:24]), Missed: binary.BigEndian.Uint64(w0[24:32]),
		Commit: db.GetState(Address, slot(kOracleVoter, addrHash(staker), 1)),
		Window: binary.BigEndian.Uint64(w2[0:8]), ReportRound: binary.BigEndian.Uint64(w2[8:16]),
	}
}

func writeVoter(db StateDB, staker common.Address, v voter) {
	var w0, w2 common.Hash
	binary.BigEndian.PutUint64(w0[0:8], v.Round)
	binary.BigEndian.PutUint64(w0[8:16], v.CommitSeats)
	binary.BigEndian.PutUint64(w0[16:24], v.RevealSeats)
	binary.BigEndian.PutUint64(w0[24:32], v.Missed)
	binary.BigEndian.PutUint64(w2[0:8], v.Window)
	binary.BigEndian.PutUint64(w2[8:16], v.ReportRound)
	db.SetState(Address, slot(kOracleVoter, addrHash(staker), 0), w0)
	db.SetState(Address, slot(kOracleVoter, addrHash(staker), 1), v.Commit)
	db.SetState(Address, slot(kOracleVoter, addrHash(staker), 2), w2)
}

func voteCount(db StateDB, round uint64) uint64 {
	return u64(db.GetState(Address, slot(kOracleCount, hashOfU64(round), 0)))
}

func voteAt(db StateDB, round, i uint64) common.Address {
	return common.BytesToAddress(db.GetState(Address, slot(kOracleList, hashOfU64(round), i)).Bytes())
}

// window is the window of the missed reveals which the round belongs to: the counts are reset after each RevealReset rounds.
func oracleWindow(o *params.ZBFTOracleConfig, round uint64) uint64 {
	return (round - 1) / o.RevealReset
}

func packReport(price *big.Int, confidence uint8) common.Hash {
	v := new(big.Int).Lsh(price, 8)
	v.Or(v, big.NewInt(int64(confidence)))
	return common.BigToHash(v)
}

func unpackReport(h common.Hash) Report {
	v := h.Big()
	return Report{Price: new(big.Int).Rsh(v, 8), Confidence: uint8(h[31])}
}

// OracleCommit is what a voter commits to: the hash of its prices of a round, the salt, the voter and the chain (a commit of another chain
// or voter is not a commit of this one).
func OracleCommit(chainID *big.Int, voter common.Address, salt common.Hash, reports []Report) common.Hash {
	buf := make([]byte, 0, 64+20+32+1+16*len(reports))
	buf = append(buf, "zbft/oracle/1"...)
	buf = append(buf, common.BigToHash(chainID).Bytes()...)
	buf = append(buf, voter.Bytes()...)
	buf = append(buf, salt.Bytes()...)
	buf = append(buf, byte(len(reports)))
	for _, r := range reports {
		var pb [15]byte
		if r.Price != nil && r.Price.Sign() >= 0 && r.Price.BitLen() <= 120 {
			r.Price.FillBytes(pb[:])
		}
		buf = append(buf, pb[:]...)
		buf = append(buf, r.Confidence)
	}
	return crypto.Keccak256Hash(buf)
}

// DecodeOracleVote reads the input of the operation (without the operation byte): commit (32), salt (32), n (1), n x (price (15),
// confidence (1)). n is 0 (nothing revealed) or the number of symbols.
func DecodeOracleVote(input []byte, symbols int) (commit, salt common.Hash, reports []Report, err error) {
	if len(input) < 65 {
		return commit, salt, nil, ErrOracleInput
	}
	copy(commit[:], input[:32])
	copy(salt[:], input[32:64])
	n := int(input[64])
	if (n != 0 && n != symbols) || len(input) != 65+16*n {
		return commit, salt, nil, ErrOracleInput
	}
	for i := 0; i < n; i++ {
		e := input[65+16*i : 65+16*(i+1)]
		reports = append(reports, Report{Price: new(big.Int).SetBytes(e[:15]), Confidence: e[15]})
	}
	return commit, salt, reports, nil
}

// EncodeOracleVote is the input of the operation (with the operation byte, op is 0x07).
func EncodeOracleVote(op byte, commit, salt common.Hash, reports []Report) []byte {
	out := []byte{op}
	out = append(out, commit.Bytes()...)
	out = append(out, salt.Bytes()...)
	out = append(out, byte(len(reports)))
	for _, r := range reports {
		var pb [15]byte
		r.Price.FillBytes(pb[:])
		out = append(out, pb[:]...)
		out = append(out, r.Confidence)
	}
	return out
}

// Vote is the vote of a staker in the round of the block: it commits and, if it committed in the round before, reveals. A reveal which
// does not open the commit is a missed reveal (counted, no revert); a price or a confidence out of range reverts. The staker needs
// OracleMinSeats seats and must not be jailed.
func Vote(db StateDB, p *Params, staker common.Address, height uint64, commit, salt common.Hash, reports []Report) error {
	if !p.OracleOn() {
		return ErrOracleOff
	}
	o := p.Oracle
	if Seats(db, staker) < o.MinSeats {
		return ErrOracleSeats
	}
	if Jailed(db, staker, p.TermOf(height)) {
		return ErrOracleJailed
	}
	r := p.OracleRound(height)
	v := readVoter(db, staker)
	if v.Round == r {
		return ErrOracleVoted
	}
	count := voteCount(db, r)
	if count >= o.MaxVoters {
		return ErrOracleFull
	}
	if len(reports) != 0 && len(reports) != len(o.Symbols) {
		return ErrOracleInput
	}
	// the reveal: only a voter which committed in the round before can reveal
	reveal := v.Round != 0 && v.Round == r-1 && len(reports) == len(o.Symbols)
	if v.Round != 0 && v.Round == r-1 {
		if OracleCommit(p.ChainID, staker, salt, reports) != v.Commit {
			// the commit is not opened (also a vote with no reports): a missed reveal
			if v.Window != oracleWindow(o, r) {
				v.Window, v.Missed = oracleWindow(o, r), 0
			}
			v.Missed++
			reveal = false
		} else if reveal {
			for _, rp := range reports {
				if rp.Price.Sign() <= 0 || rp.Price.Cmp(maxOraclePrice) >= 0 || rp.Confidence == 0 || rp.Confidence > 100 {
					return ErrOracleReport
				}
			}
		}
	}
	Init(db)
	if reveal {
		for i, rp := range reports {
			db.SetState(Address, slot(kOracleReport, addrHash(staker), uint64(i)), packReport(rp.Price, rp.Confidence))
		}
		v.ReportRound = r
		v.RevealSeats = v.CommitSeats
	}
	v.Commit, v.Round, v.CommitSeats = commit, r, Seats(db, staker)
	writeVoter(db, staker, v)
	db.SetState(Address, slot(kOracleList, hashOfU64(r), count), addrHash(staker))
	db.SetState(Address, slot(kOracleCount, hashOfU64(r), 0), hashOfU64(count+1))
	return nil
}

// PriceInfo is a closed round of a symbol.
type PriceInfo struct {
	Round   uint64
	Price   *big.Int
	Time    uint64
	Success bool
}

// OracleHead is the last closed round (0: none).
func OracleHead(db StateDB) uint64 {
	return u64(db.GetState(Address, slot(kOracleHead, common.Hash{}, 0)))
}

func priceSlots(symbol int, round uint64) (common.Hash, common.Hash) {
	ring := round % params.OracleHistory
	return slot(kOraclePrice, hashOfU64(uint64(symbol)), ring*2), slot(kOraclePrice, hashOfU64(uint64(symbol)), ring*2+1)
}

// PriceOf is the price of a symbol in a closed round, as far as the state keeps it (the last OracleHistory rounds).
func PriceOf(db StateDB, symbol int, round uint64) (PriceInfo, bool) {
	a, b := priceSlots(symbol, round)
	w := db.GetState(Address, b)
	if binary.BigEndian.Uint64(w[0:8]) != round || round == 0 {
		return PriceInfo{}, false
	}
	return PriceInfo{Round: round, Price: db.GetState(Address, a).Big(), Time: binary.BigEndian.Uint64(w[8:16]), Success: w[16] == 1}, true
}

// Price is the price of a symbol of the last closed round (the zero price of round 0 before the first close).
func Price(db StateDB, p *Params, symbol string) (PriceInfo, error) {
	if !p.OracleOn() {
		return PriceInfo{}, ErrOracleOff
	}
	for i, s := range p.Oracle.Symbols {
		if s == symbol {
			if pi, ok := PriceOf(db, i, OracleHead(db)); ok {
				return pi, nil
			}
			return PriceInfo{Price: new(big.Int)}, nil
		}
	}
	return PriceInfo{}, ErrOracleSymbol
}

// VoterInfo is the state of a voter for the RPC.
type VoterInfo struct {
	Round, CommitSeats, RevealSeats, Missed, ReportRound uint64
	Commit                                               common.Hash
}

// OracleVoter is the record of a staker.
func OracleVoter(db StateDB, staker common.Address) VoterInfo {
	v := readVoter(db, staker)
	return VoterInfo{Round: v.Round, CommitSeats: v.CommitSeats, RevealSeats: v.RevealSeats, Missed: v.Missed, ReportRound: v.ReportRound, Commit: v.Commit}
}

// OracleVotes is how many voters the round has voted so far.
func OracleVotes(db StateDB, round uint64) uint64 { return voteCount(db, round) }

// oracleEntry is a voter of the round while it closes.
type oracleEntry struct {
	staker  common.Address
	v       voter
	dirty   bool
	weight  uint64 // seats which count (0: its reveal is not used)
	avail   bool   // its reports still count for the symbols to come
	penalty uint64 // basis points of the stake it is fined (0: none)
	score   *big.Int
}

type oracleReport struct {
	e     *oracleEntry
	price *big.Int
	conf  uint64
}

// ProcessOracle closes the round which ends with the block at height (nothing for another block). It can not fail: the block must
// not be invalid for a price, so every arithmetic is big.Int and a symbol which can not be priced keeps its last price.
func ProcessOracle(db StateDB, p *Params, height, blockTime uint64) {
	if !p.OracleCloses(height) {
		return
	}
	o := p.Oracle
	r := height / o.VotePeriod
	Init(db)
	bonded := new(big.Int).Div(counter(db, cBonded), p.SeatSize)
	n := voteCount(db, r)
	var prevN uint64
	if r > 1 {
		prevN = voteCount(db, r-1)
	}
	full := n >= o.MaxVoters
	wid := oracleWindow(o, r)
	term := p.TermOf(height)

	entries := make([]*oracleEntry, 0, n+prevN)
	for i := uint64(0); i < n; i++ {
		st := voteAt(db, r, i)
		entries = append(entries, &oracleEntry{staker: st, v: readVoter(db, st)})
	}
	// the voters of the round before which did not vote in this one missed their reveal (not when the round was full: they could not)
	for i := uint64(0); i < prevN; i++ {
		st := voteAt(db, r-1, i)
		v := readVoter(db, st)
		if v.Round == r {
			continue
		}
		e := &oracleEntry{staker: st, v: v}
		if v.Round == r-1 && v.Commit != (common.Hash{}) && !full {
			if e.v.Window != wid {
				e.v.Window, e.v.Missed = wid, 0
			}
			e.v.Missed++
			e.dirty = true
		}
		entries = append(entries, e)
	}
	// the voters which missed more reveals than the threshold in the window are fined and not heard in this round
	for _, e := range entries {
		if e.v.Window == wid && e.v.Missed > o.RevealThreshold {
			e.penalty = o.SlashCapBps
			e.v.Missed = 0
			e.dirty = true
		}
		if e.v.Round == r && e.v.ReportRound == r && e.penalty == 0 && !Jailed(db, e.staker, term) {
			w := e.v.RevealSeats
			if now := Seats(db, e.staker); now < w {
				w = now
			}
			e.weight = w
			e.avail = w > 0
		}
		e.score = new(big.Int)
	}

	quorum := new(big.Int).SetUint64(o.QuorumBps)
	infos := make([]PriceInfo, len(o.Symbols))
	head := OracleHead(db)
	for s := range o.Symbols {
		prev := new(big.Int)
		if pi, ok := PriceOf(db, s, head); ok {
			prev = pi.Price
		}
		infos[s] = PriceInfo{Round: r, Price: prev, Time: blockTime}
		var reps []oracleReport
		total := new(big.Int)
		for _, e := range entries {
			if !e.avail {
				continue
			}
			rp := unpackReport(db.GetState(Address, slot(kOracleReport, addrHash(e.staker), uint64(s))))
			reps = append(reps, oracleReport{e: e, price: rp.Price, conf: uint64(rp.Confidence)})
			total.Add(total, new(big.Int).SetUint64(e.weight))
		}
		if uint64(len(reps)) < o.MinReporters || len(reps) == 0 ||
			new(big.Int).Mul(total, big.NewInt(bps)).Cmp(new(big.Int).Mul(quorum, bonded)) < 0 {
			continue
		}
		sort.SliceStable(reps, func(i, j int) bool {
			if c := reps[i].price.Cmp(reps[j].price); c != 0 {
				return c < 0
			}
			return bytes.Compare(reps[i].e.staker[:], reps[j].e.staker[:]) < 0
		})
		median := new(big.Int)
		cum := new(big.Int)
		for _, rp := range reps {
			cum.Add(cum, new(big.Int).SetUint64(rp.e.weight))
			if new(big.Int).Lsh(cum, 1).Cmp(total) >= 0 {
				median = rp.price
				break
			}
		}
		if median.Sign() <= 0 {
			continue
		}
		num, den := new(big.Int), new(big.Int)
		threshold := new(big.Int).SetUint64(o.OutlierPercent)
		for _, rp := range reps {
			// the difference in whole percent, truncated toward zero as the contract does
			ratio := new(big.Int).Sub(median, rp.price)
			ratio.Mul(ratio, big.NewInt(100))
			ratio.Quo(ratio, median)
			if new(big.Int).Abs(ratio).Cmp(threshold) > 0 {
				// an outlier: out of the symbols to come, fined once
				rp.e.avail = false
				if rp.e.penalty == 0 {
					sq := new(big.Int).Mul(ratio, ratio)
					if sq.Cmp(new(big.Int).SetUint64(o.SlashThreshold)) > 0 {
						rate := sq.Sub(sq, new(big.Int).SetUint64(o.SlashThreshold))
						rate.Mul(rate, new(big.Int).SetUint64(rp.conf))
						rate.Mul(rate, new(big.Int).SetUint64(o.SlashBaseBps))
						rate.Quo(rate, big.NewInt(bps))
						if cp := new(big.Int).SetUint64(o.SlashCapBps); rate.Cmp(cp) > 0 {
							rate = cp
						}
						rp.e.penalty = rate.Uint64()
						rp.e.dirty = true
					}
				}
				continue
			}
			cw := new(big.Int).Mul(new(big.Int).SetUint64(rp.conf), new(big.Int).SetUint64(rp.e.weight))
			num.Add(num, new(big.Int).Mul(rp.price, cw))
			den.Add(den, cw)
			rp.e.score.Add(rp.e.score, cw)
		}
		if den.Sign() > 0 {
			infos[s].Price = num.Quo(num, den)
			infos[s].Success = true
		}
	}

	// the state: the prices, the voters, the fines, the scores
	for s, pi := range infos {
		a, b := priceSlots(s, r)
		db.SetState(Address, a, hashOfBig(pi.Price))
		var w common.Hash
		binary.BigEndian.PutUint64(w[0:8], r)
		binary.BigEndian.PutUint64(w[8:16], pi.Time)
		if pi.Success {
			w[16] = 1
		}
		db.SetState(Address, b, w)
	}
	db.SetState(Address, slot(kOracleHead, common.Hash{}, 0), hashOfU64(r))
	scoring := p.oracleScoring()
	for _, e := range entries {
		if e.dirty {
			writeVoter(db, e.staker, e.v)
		}
		if e.penalty > 0 {
			amount := new(big.Int).Mul(Stake(db, p, e.staker), new(big.Int).SetUint64(e.penalty))
			amount.Quo(amount, big.NewInt(bps))
			AddDebt(db, p, e.staker, debtOracle, capToRoom(amount, Stake(db, p, e.staker), debtOf(db, e.staker, debtOracle)))
		}
		if scoring && e.score.Sign() > 0 {
			addScore(db, term, e.staker, e.score)
		}
	}
	// the votes of the round before are not needed any more
	for i := uint64(0); i < prevN; i++ {
		db.SetState(Address, slot(kOracleList, hashOfU64(r-1), i), common.Hash{})
	}
	if prevN > 0 {
		db.SetState(Address, slot(kOracleCount, hashOfU64(r-1), 0), common.Hash{})
	}
}

// addScore adds to the score of a staker in a term (the first score puts it in the list of the scorers of the term).
func addScore(db StateDB, term uint64, staker common.Address, d *big.Int) {
	sk := slot(kOracleScore, scoreKey(term, staker), 0)
	cur := db.GetState(Address, sk).Big()
	if cur.Sign() == 0 {
		count := scorerCount(db, term)
		db.SetState(Address, slot(kOracleScorers, hashOfU64(term), count), addrHash(staker))
		db.SetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 0), hashOfU64(count+1))
	}
	db.SetState(Address, sk, hashOfBig(cur.Add(cur, d)))
	total := db.GetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 1)).Big()
	db.SetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 1), hashOfBig(total.Add(total, d)))
}

func scoreKey(term uint64, staker common.Address) common.Hash {
	return crypto.Keccak256Hash(hashOfU64(term).Bytes(), staker.Bytes())
}

func scorerCount(db StateDB, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 0)))
}

func scoreTotal(db StateDB, term uint64) *big.Int {
	return db.GetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 1)).Big()
}

// OracleScore is the score of a staker in a term which is not paid yet.
func OracleScore(db StateDB, term uint64, staker common.Address) *big.Int {
	return db.GetState(Address, slot(kOracleScore, scoreKey(term, staker), 0)).Big()
}

// payScorer pays the i-th scorer of the term its share of the cut (floor of cut x score / total) as a reward which it claims with the
// claim operation, and deletes its score. The coin moves from the rewards to the key rewards, as for a key (settleKey). It returns what it paid.
func payScorer(db StateDB, term uint64, i uint64, cut, total *big.Int) *big.Int {
	st := common.BytesToAddress(db.GetState(Address, slot(kOracleScorers, hashOfU64(term), i)).Bytes())
	sk := slot(kOracleScore, scoreKey(term, st), 0)
	score := db.GetState(Address, sk).Big()
	paid := new(big.Int)
	if total.Sign() > 0 && score.Sign() > 0 {
		paid.Mul(cut, score)
		paid.Quo(paid, total)
	}
	if paid.Sign() > 0 {
		reward := KeyReward(db, st)
		db.SetState(Address, slot(kKeyReward, addrHash(st), 0), hashOfBig(reward.Add(reward, paid)))
		addCounter(db, cKeyRewards, paid)
		_ = subCounter(db, cRewards, paid)
	}
	db.SetState(Address, sk, common.Hash{})
	db.SetState(Address, slot(kOracleScorers, hashOfU64(term), i), common.Hash{})
	return paid
}

// clearScores deletes the meta of the scores of a term (its scorers were paid and deleted).
func clearScores(db StateDB, term uint64) {
	db.SetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 0), common.Hash{})
	db.SetState(Address, slot(kOracleScoreMeta, hashOfU64(term), 1), common.Hash{})
}
