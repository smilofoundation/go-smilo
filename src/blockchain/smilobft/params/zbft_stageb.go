package params

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"sync"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// ZBFTStageB is stage B of ZBFT (docs/zbft-stage-b.md): the seats are notes of a private tree and the keys of a term are registered by
// a zero knowledge proof. nil: the chain is stage A (the staking of public stakers), and nothing here applies. A chain is stage A or
// stage B, not both: a stage B chain lists no stakers, only notes.
type ZBFTStageB struct {
	// Keys are the verifying keys of the five circuits (hex, the blob of stageb.ParseVerifyingKey), made by the ceremony of the chain.
	Keys ZBFTStageBKeys `json:"keys"`
	// RelayFee is what a relayer is paid from the note it serves, in wei (below 2^64): the same for every operation.
	RelayFee *big.Int `json:"relay-fee"`
	// SeatFloorBps is the part of a seat (basis points of seat-size) a note must still hold to register for a term.
	SeatFloorBps uint64 `json:"seat-floor-bps"`
	// RegMargin is how many blocks before a registration window closes a deposit or a bond is refused (a note made later could not
	// register in that window with the proof it was made with).
	RegMargin uint64 `json:"reg-margin"`
	// MinSeats is the least number of live seat notes an exit leaves (default 7: the committee of a BFT chain must be possible).
	MinSeats uint64 `json:"min-seats,omitempty"`
	// RotationBps is the part of the live seats (basis points) which must have registered a key for a term for the chain to rotate to the
	// keys of that term, else the chain stops (docs/zbft-stage-b.md, Rotation). Default 6666 (two thirds), at least 5000, at most 10000.
	RotationBps uint64 `json:"rotation-bps,omitempty"`
	// SettleBlocks is S of the document: the blocks the settlement of a verdict list is given in the windows of a term (default 1024, the
	// chunks of 64 keys of the largest list). A chain with fewer keys may say less; if it is too little for the keys of a term the
	// registration for the term after waits for the verdicts, the rotation is refused and the chain stops: it fails stop, it is not captured.
	SettleBlocks uint64 `json:"settle-blocks,omitempty"`
	// AnonRegisters and AnonOther are the lanes of a block (docs/zbft-stage-b.md, the carrier): the most registrations, and the most exits,
	// bonds and unshields together, a block holds (default 24 and 8, each 1 to 255). The count of a block is kept in the state.
	AnonRegisters uint64 `json:"anon-registers-per-block,omitempty"`
	AnonOther     uint64 `json:"anon-other-per-block,omitempty"`
	// ReportReward is what the reporter of an equivocation is paid, in wei (below 2^96), from the pool of the term of the guilty key; 0
	// (the default): nothing. It must stay below the least penalty of a guilty key (see checkStageB).
	ReportReward *big.Int `json:"report-reward,omitempty"`
	// ReportBond is what an accusation of the rules of the paper (slash-rule-bps) costs its sender, in wei (below 2^96): the exact value of the
	// call. It comes back with the reward of the reporter when the accused does not answer, and goes to the pool of the term of the accused
	// when it answers. Needed when slash-rule-bps is set, refused otherwise, and at least report-reward.
	ReportBond *big.Int `json:"report-bond,omitempty"`
	// Notes are the seat notes of the genesis, in the order of the tree. Their coin is the balance of the reserved account at the
	// genesis (seat-size each, taken from nothing), so the alloc of the genesis must not give coin to the account.
	Notes []ZBFTStageBNote `json:"notes"`
}

// ZBFTStageBKeys are the five verifying keys.
type ZBFTStageBKeys struct {
	Register hexutil.Bytes `json:"register"`
	Deposit  hexutil.Bytes `json:"deposit"`
	Exit     hexutil.Bytes `json:"exit"`
	Bond     hexutil.Bytes `json:"bond"`
	Unshield hexutil.Bytes `json:"unshield"`
}

// ZBFTStageBNote is a seat note of the genesis: its commitment, and the key of the term 0 it holds (the genesis builds the list of the
// term 0 as the chain would).
type ZBFTStageBNote struct {
	Commit hexutil.Bytes  `json:"commit"` // 32 bytes, below the order of the field
	Key    *ZBFTStageBKey `json:"key,omitempty"`
}

// ZBFTStageBKey is a key of the term 0 of a genesis note. The proof of possession is over staking.AnonKeyMessage with the term 0 and
// the commitment of the note (no nullifier and no relayer: zero).
type ZBFTStageBKey struct {
	Seal common.Address `json:"seal"`
	BLS  hexutil.Bytes  `json:"bls"` // 48 bytes
	POP  hexutil.Bytes  `json:"pop"` // 96 bytes
}

const (
	// StageBRotationBps is the default of rotation-bps, StageBMinRotationBps its least value.
	StageBRotationBps    = 6666
	StageBMinRotationBps = 5000
	// StageBMinCommittee is the least number of keys a term must have to be the committee: the least committee the engine runs with.
	StageBMinCommittee = 4
	// StageBMaxForkKeys is the most keys a recovery fork names (each is a BLS key checked by every node in the block of the fork).
	StageBMaxForkKeys = 1024
	// StageBMinSeats is the least number of live seats of a stage B chain (and the least number of genesis notes).
	StageBMinSeats = 7
	// StageBSettle is S of the document: the blocks of the settlement of a verdict list (1,024 chunks of 64 keys).
	StageBSettle = 1024
	// The lanes of a block: registrations, and the other anonymous operations (the most a lane may be is 255: its count shares a word with the height).
	StageBAnonRegisters = 24
	StageBAnonOther     = 8
	StageBAnonMaxLane   = 255
)

// TermOfBlock is the term of a block (the blocks 1 to term-length are the term 0), 0 with no terms.
func (c *ZBFTConfig) TermOfBlock(height uint64) uint64 {
	if c.TermLength == 0 || height == 0 {
		return 0
	}
	return (height - 1) / c.TermLength
}

// StageBOn says whether the chain is stage B.
func (c *ZBFTConfig) StageBOn() bool { return c != nil && c.StageB != nil }

// MinSeatsOrDefault is min-seats with its default.
func (b *ZBFTStageB) MinSeatsOrDefault() uint64 {
	if b.MinSeats == 0 {
		return StageBMinSeats
	}
	return b.MinSeats
}

// RotationBpsOrDefault is rotation-bps with its default.
func (b *ZBFTStageB) RotationBpsOrDefault() uint64 {
	if b.RotationBps == 0 {
		return StageBRotationBps
	}
	return b.RotationBps
}

// AnonRegistersOrDefault and AnonOtherOrDefault are the lanes of a block with their defaults.
func (b *ZBFTStageB) AnonRegistersOrDefault() uint64 {
	if b.AnonRegisters == 0 {
		return StageBAnonRegisters
	}
	return b.AnonRegisters
}

func (b *ZBFTStageB) AnonOtherOrDefault() uint64 {
	if b.AnonOther == 0 {
		return StageBAnonOther
	}
	return b.AnonOther
}

// SettleBlocksOrDefault is settle-blocks with its default.
func (b *ZBFTStageB) SettleBlocksOrDefault() uint64 {
	if b.SettleBlocks == 0 {
		return StageBSettle
	}
	return b.SettleBlocks
}

// the parsed keys of a config, by the hash of their bytes: a node parses the five keys (a subgroup check each) once, not for each call.
var (
	stageBKeysMu    sync.Mutex
	stageBKeysCache = map[[32]byte]*stageb.Keys{}
)

// VerifyingKeys are the keys of the chain, parsed (and checked) once.
func (b *ZBFTStageB) VerifyingKeys() (*stageb.Keys, error) {
	h := sha256.New()
	for _, k := range [][]byte{b.Keys.Register, b.Keys.Deposit, b.Keys.Exit, b.Keys.Bond, b.Keys.Unshield} {
		var n [8]byte
		for i := 0; i < 8; i++ {
			n[7-i] = byte(len(k) >> (8 * i))
		}
		h.Write(n[:])
		h.Write(k)
	}
	var id [32]byte
	copy(id[:], h.Sum(nil))
	stageBKeysMu.Lock()
	defer stageBKeysMu.Unlock()
	if k, ok := stageBKeysCache[id]; ok {
		return k, nil
	}
	var vk [5]*stageb.VerifyingKey
	for i, raw := range [][]byte{b.Keys.Register, b.Keys.Deposit, b.Keys.Exit, b.Keys.Bond, b.Keys.Unshield} {
		var err error
		if vk[i], err = stageb.ParseVerifyingKey(raw); err != nil {
			return nil, fmt.Errorf("zbft: stage B key %d: %w", i, err)
		}
	}
	k, err := stageb.NewKeys(vk[0], vk[1], vk[2], vk[3], vk[4])
	if err != nil {
		return nil, fmt.Errorf("zbft: %w", err)
	}
	stageBKeysCache[id] = k
	return k, nil
}

// ZBFTAccusationBatch is how many accusations a block settles at its end, and the margin an accusation keeps from the end of the evidence
// window of its term (staking.maxPromote is this value).
const ZBFTAccusationBatch = 128

// LeastPenalty is the least that a guilty key costs its seat: seat-floor-bps of a seat (the least a registered note holds) at the least base
// rate of a fault: an equivocation (slash-equivocation-bps, its default 1000 when unset) or, when the rules of the paper are enforced, a
// breach of one of them (slash-rule-bps).
func (b *ZBFTStageB) LeastPenalty(c *ZBFTConfig) *big.Int {
	eq, _, _, _ := c.Slashing()
	if c.SlashRuleBps > 0 && c.SlashRuleBps < eq {
		eq = c.SlashRuleBps
	}
	floor := new(big.Int).Mul(c.SeatSize, new(big.Int).SetUint64(b.SeatFloorBps))
	floor.Quo(floor, big.NewInt(10000))
	floor.Mul(floor, new(big.Int).SetUint64(eq))
	return floor.Quo(floor, big.NewInt(10000))
}

// checkStageB is the rule of the stage B config against the config of the chain it is in.
func (c *ZBFTConfig) checkStageB() error {
	b := c.StageB
	if !c.Terms() {
		return errors.New("zbft: stage B needs terms (term-length)")
	}
	if len(c.Stakers) != 0 {
		return errors.New("zbft: a stage B chain lists no stakers (stakers), only notes (stage-b.notes)")
	}
	switch {
	case c.Oracle != nil:
		return errors.New("zbft: stage B has no oracle (the votes are by staker address)")
	case c.JailTerms > 0:
		return errors.New("zbft: jail-terms does not apply to stage B (no jail: a missed reveal adds to the rate of the verdict, slash-reveal-bps)")
	case c.MinSample < MinSilentSample:
		return fmt.Errorf("zbft: stage B sets all the fees aside, so a reward is paid for the keys judged active: min-sample must be at least %d blocks (the proofs are made by the proposers, and a verdict on a block or two would be theirs)", MinSilentSample)
	case c.ReporterShareBps > 0:
		return errors.New("zbft: reporter-share-bps is stage A: the reporter of stage B is paid stage-b.report-reward, a fixed amount")
	case c.RewardShareBps != 10000:
		return errors.New("zbft: stage B sets all the fees aside for the pool of the term: reward-share-bps must be 10000")
	}
	if c.SeatSize.BitLen() > stageb.MaxBalanceBits {
		return errors.New("zbft: seat-size is not below 2^96 (a note could not be spent)")
	}
	if b.RelayFee == nil || b.RelayFee.Sign() < 0 || b.RelayFee.BitLen() > 64 {
		return errors.New("zbft: stage-b.relay-fee is needed and below 2^64")
	}
	if b.RelayFee.Cmp(c.SeatSize) >= 0 {
		return errors.New("zbft: stage-b.relay-fee is not below seat-size")
	}
	if b.SeatFloorBps == 0 || b.SeatFloorBps > 10000 {
		return errors.New("zbft: stage-b.seat-floor-bps is 1 to 10000")
	}
	if r := b.ReportReward; r != nil {
		if r.Sign() < 0 || r.BitLen() > stageb.MaxBalanceBits {
			return errors.New("zbft: stage-b.report-reward is 0 to below 2^96")
		}
		// a holder which reports its own guilty key collects the reward from a pool its own seats share: the reward must be below what the
		// key loses. A note holds two keys, and both may be reported (each pays its reward, and the penalties of the two together are
		// at least 1.9 times the least one at the default rates, and at least the least one whatever the rates): so twice the reward must
		// stay below the least penalty (the least balance of a note which registers, at the least rate of a guilty key)
		if least := b.LeastPenalty(c); r.Sign() > 0 && new(big.Int).Lsh(r, 1).Cmp(least) >= 0 {
			return fmt.Errorf("zbft: twice stage-b.report-reward %s is not below the least penalty of a guilty key (%s)", r, least)
		}
	}
	if c.SlashRuleBps == 0 {
		if b.ReportBond != nil && b.ReportBond.Sign() != 0 {
			return errors.New("zbft: stage-b.report-bond is for the rules of the paper (slash-rule-bps): it is 0")
		}
	} else {
		bond := b.ReportBond
		if bond == nil || bond.Sign() <= 0 || bond.BitLen() > stageb.MaxBalanceBits {
			return errors.New("zbft: slash-rule-bps needs stage-b.report-bond: above 0 and below 2^96 (an accusation which can fail costs its sender a bond)")
		}
		// a holder which accuses an honest key of its own to collect the reward must lose by it when the key answers: the bond goes to the
		// pool of the term, which the holder shares with the others
		if r := b.ReportReward; r != nil && bond.Cmp(r) < 0 {
			return fmt.Errorf("zbft: stage-b.report-bond %s is below stage-b.report-reward %s: an accusation which is answered must cost more than the reward it chases", bond, r)
		}
	}
	minSeats := b.MinSeatsOrDefault()
	if minSeats < StageBMinSeats {
		return fmt.Errorf("zbft: stage-b.min-seats %d is below %d", minSeats, StageBMinSeats)
	}
	if uint64(len(b.Notes)) < minSeats || len(b.Notes) > stageb.MaxKeys {
		return fmt.Errorf("zbft: the genesis has %d notes, it needs at least min-seats (%d) and at most %d", len(b.Notes), minSeats, stageb.MaxKeys)
	}
	if b.RotationBps != 0 && (b.RotationBps < StageBMinRotationBps || b.RotationBps > 10000) {
		return fmt.Errorf("zbft: stage-b.rotation-bps %d is %d to 10000 (the default is %d)", b.RotationBps, StageBMinRotationBps, StageBRotationBps)
	}
	if b.AnonRegisters > StageBAnonMaxLane || b.AnonOther > StageBAnonMaxLane {
		return fmt.Errorf("zbft: stage-b.anon-registers-per-block (%d) and anon-other-per-block (%d) are 1 to %d", b.AnonRegisters, b.AnonOther, StageBAnonMaxLane)
	}
	if b.SettleBlocks > StageBSettle {
		return fmt.Errorf("zbft: stage-b.settle-blocks %d is 1 to %d", b.SettleBlocks, StageBSettle)
	}
	// the windows of a term (docs/zbft-stage-b.md): U + S + F + R_min <= T, with R_min a quarter of the term
	t, u, f, sb := c.TermLength, c.UnbondingPeriod, c.TermFreezeBlocks(), b.SettleBlocksOrDefault()
	if u+sb+f+t/4 > t {
		return fmt.Errorf("zbft: stage B: unbonding-period %d + settlement %d + term-freeze %d + a quarter of the term do not fit in term-length %d", u, sb, f, t)
	}
	// an accusation is taken until the end of the evidence window of its term less the window of the answer and the batch of a block (the
	// record of the key is deleted by the settlement after it): the last blocks of a term are accusable if the window and the batch fit
	// in the unbonding period with the age a message must have (accountability-delta)
	if c.SlashRuleBps > 0 {
		window, _, delta := c.Accountability()
		if window >= u || ZBFTAccusationBatch+delta >= u-window { // written so that it does not wrap
			return fmt.Errorf("zbft: stage B: innocence-window %d + %d (the accusations a block settles) + accountability-delta %d must be below unbonding-period %d, or the last blocks of a term cannot be accused", window, ZBFTAccusationBatch, delta, u)
		}
	}
	for i, fk := range c.RecoveryForks {
		if len(fk.Eject) > 0 {
			return fmt.Errorf("zbft: recovery fork %d ejects stakers: a stage B chain has none (the fork names keys)", i)
		}
		if len(fk.Members) > c.MaxCommittee() || len(fk.Keys) > StageBMaxForkKeys {
			return fmt.Errorf("zbft: recovery fork %d has more members than the committee (%d) or more keys than a fork may name (%d)", i, c.MaxCommittee(), StageBMaxForkKeys)
		}
		// a fork at the end of a term is a fork of a stop: its members are keys of the term which ends (registered, a BLS key is used once)
		// so the keys of the term which starts are given
		if c.TermOfBlock(fk.Block+1) != c.TermOfBlock(fk.Block) && len(fk.Keys) == 0 {
			return fmt.Errorf("zbft: recovery fork %d is at the end of a term: it needs keys (the keys of the next term)", i)
		}
	}
	if b.RegMargin == 0 || b.RegMargin > t/4 {
		return fmt.Errorf("zbft: stage-b.reg-margin %d is 1 to a quarter of the term (%d)", b.RegMargin, t/4)
	}
	seals := map[common.Address]bool{}
	blsKeys := map[string]bool{}
	commits := map[string]bool{}
	withKey := 0
	for i, n := range b.Notes {
		if _, err := stageb.ElementFromBytes(n.Commit); err != nil {
			return fmt.Errorf("zbft: the genesis note %d: %w", i, err)
		}
		if commits[string(n.Commit)] {
			return fmt.Errorf("zbft: the genesis note %d has the commitment of an earlier one", i)
		}
		commits[string(n.Commit)] = true
		if n.Key == nil {
			continue
		}
		withKey++
		k := n.Key
		if k.Seal == (common.Address{}) || len(k.BLS) != 48 || len(k.POP) != 96 {
			return fmt.Errorf("zbft: the key of the genesis note %d has a wrong size (bls 48, pop 96) or the zero seal address", i)
		}
		if seals[k.Seal] || blsKeys[string(k.BLS)] {
			return fmt.Errorf("zbft: the key of the genesis note %d is used twice", i)
		}
		seals[k.Seal], blsKeys[string(k.BLS)] = true, true
		if _, err := blst.PublicKeyFromBytes(k.BLS); err != nil {
			return fmt.Errorf("zbft: the key of the genesis note %d is not a BLS public key: %w", i, err)
		}
	}
	if withKey != 1 && withKey < 4 {
		return fmt.Errorf("zbft: the genesis has %d keys of the term 0: one or at least four (a BFT network)", withKey)
	}
	if _, err := b.VerifyingKeys(); err != nil {
		return err
	}
	return nil
}

// StageBDomain is the domain constant of the chain, from its chain id.
func StageBDomain(chainID *big.Int) (fr.Element, error) { return stageb.Domain(chainID) }
