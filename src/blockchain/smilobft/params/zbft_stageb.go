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
	// ReportReward is what the reporter of an equivocation is paid, in wei (below 2^96), from the pool of the term of the guilty key; 0
	// (the default): nothing. It must stay below the least penalty of a guilty key (see checkStageB).
	ReportReward *big.Int `json:"report-reward,omitempty"`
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
	// StageBMinSeats is the least number of live seats of a stage B chain (and the least number of genesis notes).
	StageBMinSeats = 7
	// StageBSettle is S of the document: the blocks of the settlement of a verdict list (1,024 chunks of 64 keys).
	StageBSettle = 1024
)

// StageBOn says whether the chain is stage B.
func (c *ZBFTConfig) StageBOn() bool { return c != nil && c.StageB != nil }

// MinSeatsOrDefault is min-seats with its default.
func (b *ZBFTStageB) MinSeatsOrDefault() uint64 {
	if b.MinSeats == 0 {
		return StageBMinSeats
	}
	return b.MinSeats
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

// LeastPenalty is the least that a guilty key costs its seat: seat-floor-bps of a seat (the least a registered note holds) at the base
// rate of an equivocation (slash-equivocation-bps, its default 1000 when unset).
func (b *ZBFTStageB) LeastPenalty(c *ZBFTConfig) *big.Int {
	eq, _, _, _ := c.Slashing()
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
	case c.SlashRuleBps > 0 || c.InnocenceWindow > 0 || c.AccountabilityRange > 0 || c.AccountabilityDelta > 0:
		return errors.New("zbft: stage B does not enforce the rules of the paper yet (slash-rule-bps)")
	case c.JailTerms > 0 || c.SlashRevealBps > 0:
		return errors.New("zbft: jail-terms and slash-reveal-bps do not apply to stage B (no jail, and the beacon is not built for it yet)")
	case c.MinSample < MinSilentSample:
		return fmt.Errorf("zbft: stage B sets all the fees aside, so a reward is paid for the keys judged active: min-sample must be at least %d blocks (the proofs are made by the proposers, and a verdict on a block or two would be theirs)", MinSilentSample)
	case c.ReporterShareBps > 0:
		return errors.New("zbft: reporter-share-bps is stage A: the reporter of stage B is paid stage-b.report-reward, a fixed amount")
	case len(c.RecoveryForks) > 0:
		return errors.New("zbft: recovery forks are not aware of the notes yet (stage B)")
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
	minSeats := b.MinSeatsOrDefault()
	if minSeats < StageBMinSeats {
		return fmt.Errorf("zbft: stage-b.min-seats %d is below %d", minSeats, StageBMinSeats)
	}
	if uint64(len(b.Notes)) < minSeats || len(b.Notes) > stageb.MaxKeys {
		return fmt.Errorf("zbft: the genesis has %d notes, it needs at least min-seats (%d) and at most %d", len(b.Notes), minSeats, stageb.MaxKeys)
	}
	// the windows of a term (docs/zbft-stage-b.md): U + S + F + R_min <= T, with R_min a quarter of the term
	t, u, f := c.TermLength, c.UnbondingPeriod, c.TermFreezeBlocks()
	if u+StageBSettle+f+t/4 > t {
		return fmt.Errorf("zbft: stage B: unbonding-period %d + settlement %d + term-freeze %d + a quarter of the term do not fit in term-length %d", u, StageBSettle, f, t)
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
