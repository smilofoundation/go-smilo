package staking

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// Term keys (issue 252): a staker does not vote with its own key. Each term, for each seat it puts in, it registers a fresh pair of keys
// (an ECDSA seal key which signs the proposals and the headers, and a BLS key which signs the votes), and the committee is made of
// these keys, one vote each. A vote or a proposal names the term key, never the staker; the fees of a block go to the staker (the payout
// of the key). A key is registered once for ever, for one term. In this stage the staker signs the registration itself (it is a
// transaction of the staker), so the keys are not unlinkable to it: that comes with the stage of the anonymous seats.
//
// The state: for each term the count and the list of its seal addresses; for each seal address its staker, its term and its BLS key;
// the BLS keys share the "used once" table of the consensus keys of the stakers.

const (
	termKeyTag = "ZBFT-TERMKEY-v1"

	kTermCount  = 12 // term -> number of keys
	kTermList   = 13 // (term, j) -> seal address
	kSealInfo   = 14 // seal address -> 0 staker, 1 term, 2 and 3 the BLS key
	kStakerTerm = 15 // (staker, term) -> number of keys of the staker in the term
	kSealUsed   = 16 // seal address -> 1 once registered, 2 when its record was deleted (kept for ever: a seal address is never reused)
	kLastKey    = 27 // staker -> the last term it has a key for, plus one (the stake is locked until the evidence window of that term closes)
	kPrune      = 28 // 0 -> the number of terms whose keys are deleted, 1 -> the keys of the next one which are deleted, 2 -> the last block which pruned

	// MaxTermKeysPerCall bounds one registration (a proof of possession costs a pairing).
	MaxTermKeysPerCall = 32
)

var (
	ErrTermLength    = errors.New("staking: the chain has no terms (term-length is 0)")
	ErrTermNotNext   = errors.New("staking: keys can be registered for the next term only")
	ErrTermClosed    = errors.New("staking: the registration for that term is closed")
	ErrTermTooMany   = errors.New("staking: more term keys than seats")
	ErrTermEmpty     = errors.New("staking: no key to register")
	ErrNotStaker     = errors.New("staking: only a staker with seats registers term keys")
	ErrSealUsed      = errors.New("staking: the seal address was registered before")
	ErrBadSealSig    = errors.New("staking: the seal key does not sign the registration")
	ErrTermCallLimit = errors.New("staking: too many keys in one registration")
)

// TermKey is a key registered for a term.
type TermKey struct {
	Seal   common.Address // the address of the seal key: the identity of the member
	BLS    []byte         // the public BLS key, 48 bytes
	Staker common.Address // the payout: the fees of a block of this key go to the staker
	Term   uint64
}

// TermKeyInput is a key of a registration, with its two proofs.
type TermKeyInput struct {
	Seal    common.Address
	BLS     []byte // 48 bytes
	POP     []byte // the proof of possession of the BLS key (96 bytes) over TermKeyMessage
	SealSig []byte // the signature (65 bytes) of the seal key over keccak(TermKeyMessage)
}

// TermOf is the term of a block: the blocks 1 to TermLength are the term 0. With no terms (TermLength 0) it is always 0.
func (p *Params) TermOf(height uint64) uint64 {
	if p.TermLength == 0 || height == 0 {
		return 0
	}
	return (height - 1) / p.TermLength
}

// TermStart is the first block of a term.
func (p *Params) TermStart(term uint64) uint64 {
	if term == 0 {
		return 1
	}
	return term*p.TermLength + 1
}

// TermKeyMessage is what both keys of a term key sign: the tag, the chain, the term, the staker (the sender of the transaction, never
// a field of the input), the seal address and the BLS key. A signature made for another chain, term, staker or key does not verify.
func TermKeyMessage(chainID *big.Int, term uint64, staker, seal common.Address, bls []byte) []byte {
	msg := make([]byte, 0, len(termKeyTag)+32+8+20+20+len(bls))
	msg = append(msg, termKeyTag...)
	msg = append(msg, common.BigToHash(chainID).Bytes()...)
	msg = append(msg, hashOfU64(term).Bytes()[24:]...)
	msg = append(msg, staker.Bytes()...)
	msg = append(msg, seal.Bytes()...)
	return append(msg, bls...)
}

func termCount(db StateDB, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kTermCount, common.Hash{}, term)))
}

// TermKeyCount is the number of keys registered for the term.
func TermKeyCount(db StateDB, term uint64) uint64 { return termCount(db, term) }

func stakerTermCount(db StateDB, staker common.Address, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kStakerTerm, addrHash(staker), term)))
}

// SealOwner is the key of a seal address: its staker, BLS key and term. false if it was never registered.
func SealOwner(db StateDB, seal common.Address) (TermKey, bool) {
	s := addrHash(seal)
	if db.GetState(Address, slot(kSealUsed, s, 0)) != hashOfU64(1) {
		return TermKey{}, false // never registered, or its record was deleted after its evidence window
	}
	var bls [48]byte
	a, b := db.GetState(Address, slot(kSealInfo, s, 2)), db.GetState(Address, slot(kSealInfo, s, 3))
	copy(bls[:32], a[:])
	copy(bls[32:], b[:16])
	return TermKey{
		Seal:   seal,
		BLS:    bls[:],
		Staker: common.BytesToAddress(db.GetState(Address, slot(kSealInfo, s, 0)).Bytes()),
		Term:   u64(db.GetState(Address, slot(kSealInfo, s, 1))),
	}, true
}

// PayoutOf is the staker which gets the fees of the blocks of a seal address.
func PayoutOf(db StateDB, seal common.Address) (common.Address, bool) {
	k, ok := SealOwner(db, seal)
	return k.Staker, ok
}

// TermKeys are the keys of a term in the order of their registration.
func TermKeys(db StateDB, term uint64) []TermKey {
	n := termCount(db, term)
	out := make([]TermKey, 0, n)
	for j := uint64(0); j < n; j++ {
		seal := common.BytesToAddress(db.GetState(Address, slot(kTermList, hashOfU64(term), j)).Bytes())
		if k, ok := SealOwner(db, seal); ok {
			out = append(out, k)
		}
	}
	return out
}

// addTermKey writes a key (the proofs are checked by the callers).
func addTermKey(db StateDB, staker common.Address, term uint64, seal common.Address, bls []byte) {
	s := addrHash(seal)
	db.SetState(Address, slot(kSealUsed, s, 0), hashOfU64(1))
	db.SetState(Address, slot(kSealInfo, s, 0), addrHash(staker))
	db.SetState(Address, slot(kSealInfo, s, 1), hashOfU64(term))
	var a, b common.Hash
	copy(a[:], bls[:32])
	copy(b[:16], bls[32:])
	db.SetState(Address, slot(kSealInfo, s, 2), a)
	db.SetState(Address, slot(kSealInfo, s, 3), b)
	db.SetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(bls)), 0), addrHash(staker))
	n := termCount(db, term)
	db.SetState(Address, slot(kTermList, hashOfU64(term), n), s)
	db.SetState(Address, slot(kTermCount, common.Hash{}, term), hashOfU64(n+1))
	db.SetState(Address, slot(kStakerTerm, addrHash(staker), term), hashOfU64(stakerTermCount(db, staker, term)+1))
	if term+1 > u64(db.GetState(Address, slot(kLastKey, addrHash(staker), 0))) {
		db.SetState(Address, slot(kLastKey, addrHash(staker), 0), hashOfU64(term+1))
	}
}

// LastKeyTerm is the last term the staker has a key for (registered, also for a term to come).
func LastKeyTerm(db StateDB, staker common.Address) (uint64, bool) {
	v := u64(db.GetState(Address, slot(kLastKey, addrHash(staker), 0)))
	if v == 0 {
		return 0, false
	}
	return v - 1, true
}

// EvidenceEnd is the last block at which evidence against a key of the term can be in a block: the evidence is of a statement of the term
// (up to its last block) and at most UnbondingPeriod blocks old.
func (p *Params) EvidenceEnd(term uint64) uint64 {
	end := p.TermStart(term+1) - 1
	if end+p.UnbondingPeriod < end { // an unbonding period which wraps is a window with no end, not a short one
		return math.MaxUint64
	}
	return end + p.UnbondingPeriod
}

// PruneChunk is how many keys of a term which is over are deleted in a block.
const PruneChunk = 256

// PruneKeys deletes the records of the keys of the terms whose evidence window is closed (a statement of such a key can not be proved
// any more), PruneChunk keys in a block: the seal info, the entry of the list of the term. The seal address stays marked used (value 2) and
// the BLS key stays in the table of used keys, so neither is ever registered again. It is called for every block, from the end of the block
// (the state it writes is part of the state root). Once for a block: the last block which pruned is in the slot 2 of kPrune, written only by a block which prunes.
func PruneKeys(db StateDB, p *Params, height uint64) {
	if p.TermLength == 0 || p.StageB {
		return // stage B: the lists of keys are the input of the settlement which builds the verdict lists (8b2), nothing deletes them before it
	}
	term, idx := u64(db.GetState(Address, slot(kPrune, common.Hash{}, 0))), u64(db.GetState(Address, slot(kPrune, common.Hash{}, 1)))
	if height <= p.EvidenceEnd(term) {
		return // the window of the oldest term which still has keys is open
	}
	// once for a block: a second call on the same state for the same block (it has none today) would delete another chunk and the nodes
	// which called it twice would have another state root
	if last := u64(db.GetState(Address, slot(kPrune, common.Hash{}, 2))); last >= height {
		return
	}
	db.SetState(Address, slot(kPrune, common.Hash{}, 2), hashOfU64(height))
	n := termCount(db, term)
	list := hashOfU64(term)
	// the term is settled as its keys are deleted (settle.go): the reward of the active keys and the penalty of the silent ones
	settling, chunk := p.MeasureOn(), PruneChunk
	// the scorers of the oracle are paid after the keys: the cursor goes on past the keys (the term ends when both are done)
	var scorers uint64
	if settling {
		chunk = SettleChunk
		if idx == 0 {
			startSettlement(db, p, term)
		}
		if p.oracleScoring() {
			scorers = scorerCount(db, term)
		}
	}
	for i := 0; i < chunk && idx < n+scorers; i, idx = i+1, idx+1 {
		if idx >= n {
			cut, total := db.GetState(Address, slot(kPrune, common.Hash{}, slotOracleCut)).Big(), scoreTotal(db, term)
			paid := payScorer(db, term, idx-n, cut, total)
			done := db.GetState(Address, slot(kPrune, common.Hash{}, slotDistributed)).Big()
			db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), hashOfBig(done.Add(done, paid)))
			continue
		}
		seal := db.GetState(Address, slot(kTermList, list, idx))
		s := common.BytesToHash(seal.Bytes())
		if settling {
			settleKey(db, p, common.BytesToAddress(s.Bytes()), common.BytesToAddress(db.GetState(Address, slot(kSealInfo, s, 0)).Bytes()))
		}
		for j := uint64(0); j < 4; j++ {
			db.SetState(Address, slot(kSealInfo, s, j), common.Hash{})
		}
		db.SetState(Address, slot(kSealUsed, s, 0), hashOfU64(2))
		db.SetState(Address, slot(kTermList, list, idx), common.Hash{})
	}
	if idx >= n+scorers {
		if settling {
			endSettlement(db, term)
		}
		term, idx = term+1, 0
	}
	db.SetState(Address, slot(kPrune, common.Hash{}, 0), hashOfU64(term))
	db.SetState(Address, slot(kPrune, common.Hash{}, 1), hashOfU64(idx))
}

// KeysPruned is the number of terms whose keys are deleted.
func KeysPruned(db StateDB) uint64 { return u64(db.GetState(Address, slot(kPrune, common.Hash{}, 0))) }

// checkTermKey verifies the two proofs of a key and that neither of its keys was registered before.
func checkTermKey(db StateDB, p *Params, staker common.Address, term uint64, in TermKeyInput) error {
	if len(in.BLS) != blst.BLSPubkeyLength || len(in.POP) != blst.BLSSignatureLength || len(in.SealSig) != 65 {
		return ErrBadPOP
	}
	if db.GetState(Address, slot(kSealUsed, addrHash(in.Seal), 0)) != (common.Hash{}) {
		return ErrSealUsed
	}
	if db.GetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(in.BLS)), 0)) != (common.Hash{}) {
		return ErrKeyUsed
	}
	pub, err := blst.PublicKeyFromBytes(in.BLS)
	if err != nil {
		return ErrBadKey
	}
	sig, err := blst.SignatureFromBytes(in.POP)
	if err != nil || sig.IsZero() {
		return ErrBadPOP
	}
	msg := TermKeyMessage(p.ChainID, term, staker, in.Seal, in.BLS)
	if !sig.POPVerify(pub, msg) {
		return ErrBadPOP
	}
	pk, err := crypto.SigToPub(crypto.Keccak256(msg), in.SealSig)
	if err != nil || crypto.PubkeyToAddress(*pk) != in.Seal {
		return ErrBadSealSig
	}
	return nil
}

// RegisterTermKeys registers keys of a staker for the next term, from a transaction at `height`. The chain must have terms; the staker
// has seats; the term is the one after the term of the block; the registration closes `p.TermFreeze` blocks before the term starts
// (the seed of the first epoch of the term is known from then on); a staker has at most as many keys for a term as it has seats.
func RegisterTermKeys(db StateDB, p *Params, staker common.Address, term, height uint64, keys []TermKeyInput) error {
	if p.TermLength == 0 {
		return ErrTermLength
	}
	if len(keys) == 0 {
		return ErrTermEmpty
	}
	if len(keys) > MaxTermKeysPerCall {
		return ErrTermCallLimit
	}
	// whatever the freeze is, a key is never registered once the seed of the first epoch of its term is made: the registrant would
	// choose its key knowing the draw
	if err := RegistrationWindow(db, p, term, height); err != nil {
		return err
	}
	seats := Seats(db, staker)
	if seats == 0 {
		return ErrNotStaker
	}
	if stakerTermCount(db, staker, term)+uint64(len(keys)) > seats {
		return ErrTermTooMany
	}
	Init(db)
	seen := map[common.Address]bool{}
	for _, in := range keys {
		if seen[in.Seal] {
			return ErrSealUsed
		}
		seen[in.Seal] = true
		if err := checkTermKey(db, p, staker, term, in); err != nil {
			return fmt.Errorf("the key of %s: %w", in.Seal.Hex(), err)
		}
	}
	for _, in := range keys {
		addTermKey(db, staker, term, in.Seal, in.BLS)
	}
	return nil
}

// InitGenesisTermKeys writes the keys of the term 0 of the genesis (no window, the staker must have seats).
func InitGenesisTermKeys(db StateDB, p *Params, staker common.Address, keys []TermKeyInput) error {
	if p.TermLength == 0 {
		return ErrTermLength
	}
	if uint64(len(keys)) > Seats(db, staker) {
		return ErrTermTooMany
	}
	Init(db)
	for _, in := range keys {
		if err := checkTermKey(db, p, staker, 0, in); err != nil {
			return fmt.Errorf("the key of %s: %w", in.Seal.Hex(), err)
		}
		addTermKey(db, staker, 0, in.Seal, in.BLS)
	}
	return nil
}

// ParamsOf are the parameters of the staking of a chain from its config (one place for the node, the EVM and the genesis builder).
func ParamsOf(chainID *big.Int, z *params.ZBFTConfig) *Params {
	eq, rv, rep, jail := z.Slashing()
	p := &Params{ChainID: chainID, SeatSize: z.SeatSize, UnbondingPeriod: z.UnbondingPeriod, MaxCommitteeSize: z.MaxCommittee(),
		TermLength: z.TermLength, TermFreeze: z.TermFreezeBlocks(), EpochPeriod: z.EpochPeriodBlocks(),
		SlashEquivocationBps: eq, SlashRevealBps: rv, ReporterShareBps: rep, JailTerms: jail, SlashCorrelationBps: z.CorrelationBps(),
		RewardShareBps: z.RewardShareBps, SilentBps: z.SilentBps, MinSample: z.MinSample, StageB: z.StageBOn(), StageBConfig: z.StageB}
	if z.RulesOn() {
		p.SlashRuleBps = z.SlashRuleBps
		p.InnocenceWindow, p.AccountabilityRange, p.AccountabilityDelta = z.Accountability()
	}
	if z.OracleOn() {
		o := z.Oracle.Resolved()
		p.Oracle = &o
	}
	for _, f := range z.RecoveryForks {
		p.RecoveryBlocks = append(p.RecoveryBlocks, f.Block)
	}
	return p
}
