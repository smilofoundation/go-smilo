// Package staking is the native staking of ZBFT (issue 252): seats of one size bonded with the native coin, kept in the
// storage of one reserved account, with no contract, no operator key and no mint. The functions work on a state
// (storage and the nonce of the reserved account) and know nothing of the EVM: the precompile of the node moves the coin
// and calls them, the engine reads the committee from them at the end of an epoch, and the genesis builder fills them.
//
// What the state holds (all keys are hashes of a tag and a record, nothing is iterated from a map):
//   - the counters: coin bonded, coin in the unbonding queues, coin burned (a slash, later), the number of stakers, the
//     number of stakers with seats, the sequence of the next staker;
//   - an array of the stakers in the order of their first bond;
//   - for each staker: its seats, its sequence number, its consensus key (BLS, 48 bytes), and a queue of the
//     seats which were unbonded, each with its release block;
//   - for each consensus key the staker which registered it, for ever: a key is used once.
//
// The balance of the account is at least the coin bonded plus the coin in the queues: the surplus is a donation (a
// SELFDESTRUCT or a transfer can add coin) and nobody can claim it. Nothing here reads a balance.
package staking

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// StateDB is what the staking needs of the state: the storage and the nonce of the account.
type StateDB interface {
	GetState(addr common.Address, key common.Hash) common.Hash
	SetState(addr common.Address, key, value common.Hash)
	GetNonce(addr common.Address) uint64
	SetNonce(addr common.Address, nonce uint64)
}

// Params are the parameters of the genesis: they do not change for the life of the chain.
type Params struct {
	ChainID          *big.Int
	SeatSize         *big.Int // the coin of one seat
	UnbondingPeriod  uint64   // blocks between an unbond and the release of its coin
	MaxCommitteeSize int      // at most this many stakers are in the committee
	// TermLength is the blocks of a term (0: no terms, the committee is made of the stakers as before). TermFreeze is how many blocks
	// before the start of a term the registration of its keys closes (the seed of its first epoch is known from then on).
	TermLength uint64
	TermFreeze uint64
	// EpochPeriod is the blocks of an epoch (the committee is drawn for each epoch).
	EpochPeriod uint64
	// The penalties (basis points of the stake), the reporter's share of an equivocation penalty, and the terms a guilty staker is jailed.
	SlashEquivocationBps, SlashRevealBps, ReporterShareBps, JailTerms uint64
	// SlashCorrelationBps is added to the penalty of an equivocation for each key of the term which was guilty before.
	SlashCorrelationBps uint64
	// RewardShareBps is the part of the fees of a block which is set aside for the keys of its term (0: all the fees go to the staker of
	// the block, as before). SilentBps is the penalty of a staker for each of its keys which was silent in a term (basis points of the
	// coin of a seat; 0: none). MinSample is how many blocks a key must have been measured in to be judged (silent or active).
	RewardShareBps, SilentBps, MinSample uint64
	// SlashRuleBps is the penalty of a key which broke a rule of the paper (0: the rules are not enforced), InnocenceWindow the blocks an
	// accusation waits for the proof of innocence, AccountabilityRange and AccountabilityDelta the age of the messages which can be
	// accused (faults.go).
	SlashRuleBps, InnocenceWindow, AccountabilityRange, AccountabilityDelta uint64
	// RecoveryBlocks are the blocks of the recovery forks of the chain: the messages signed at such a height by the old committee and by
	// the committee of the fork are no evidence against each other (the same keys sign again at the same height and round).
	RecoveryBlocks []uint64
	// Oracle is the price oracle of the chain with its defaults resolved (oracle.go); nil: none.
	Oracle *params.ZBFTOracleConfig
	// StageB is a stage B chain (the keys of a term have no staker, nothing is settled by address: params.ZBFTStageB).
	StageB bool
	// StageBConfig is the stage B config of the chain (nil on a stage A chain).
	StageBConfig *params.ZBFTStageB
}

// Limits.
const (
	// MaxSeats bounds the seats of one staker (and keeps a seat count in 32 bits).
	MaxSeats = 1 << 32
	// MaxQueue bounds the entries of the unbonding queue of one staker: a claim walks them.
	MaxQueue = 64
)

var (
	ErrValue          = errors.New("staking: the value is not a whole number of seats")
	ErrNoSeats        = errors.New("staking: no such seats")
	ErrKeyUsed        = errors.New("staking: the consensus key is registered by another staker")
	ErrKeyRequired    = errors.New("staking: the first bond needs a consensus key and a proof of possession")
	ErrKeyGiven       = errors.New("staking: the staker has a key already: no key or proof with a further bond")
	ErrBadKey         = errors.New("staking: the consensus key is not a valid BLS public key")
	ErrBadPOP         = errors.New("staking: the proof of possession does not hold")
	ErrCommitteeFloor = errors.New("staking: the committee would have two or three members, or none")
	ErrQueueFull      = errors.New("staking: the unbonding queue is full, claim first")
	ErrNothingToClaim = errors.New("staking: nothing to claim")
	ErrTooManySeats   = errors.New("staking: too many seats")
)

// Address is the reserved account which holds the stake.
var Address = params.ZBFTStakingAddress

const (
	tagKey     = "zbft/stake/1"
	popTag     = "ZBFT-POP-v1"
	kCounter   = 1
	kStaker    = 2
	kSeats     = 3
	kSeq       = 4
	kKey       = 5
	kKeyOwner  = 7
	kQueueHead = 8
	kQueueTail = 9
	kQueue     = 10
	kRegister  = 11
)

// counters
const (
	cBonded = iota
	cUnbonding
	cBurned
	cStakers
	cActive
	cNextSeq
	cPool       // coin set aside for the reporters of equivocations (a share of the burned penalties; on a chain which sets the fees aside, what the reporters were paid from the fees and have not claimed)
	cCredit     // the rewards the reporters have earned and not claimed
	cRewards    // the fees set aside for the keys of the terms and not shared out yet (the sum of the pools of the terms)
	cKeyRewards // the rewards of active keys which were shared out and not claimed (the coin is in the account, backed when it was shared)
	cBonds      // stage B: the bonds of the accusations which wait for their answer (the coin is in the account; stage A has none)
)

func slot(kind byte, a common.Hash, i uint64) common.Hash {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], i)
	return crypto.Keccak256Hash([]byte(tagKey), []byte{kind}, a[:], n[:])
}

func addrHash(a common.Address) common.Hash { return common.BytesToHash(a.Bytes()) }

func u64(h common.Hash) uint64 { return binary.BigEndian.Uint64(h[24:]) }

func hashOfU64(v uint64) common.Hash {
	var h common.Hash
	binary.BigEndian.PutUint64(h[24:], v)
	return h
}

func hashOfBig(v *big.Int) common.Hash { return common.BigToHash(v) }

// Init makes the account safe from the clearing of empty accounts (it has a nonce, as EIP-161 asks of an account without
// code which holds state). The genesis builder and the first write both do it.
func Init(db StateDB) {
	if db.GetNonce(Address) == 0 {
		db.SetNonce(Address, 1)
	}
}

func counter(db StateDB, c uint64) *big.Int {
	return db.GetState(Address, slot(kCounter, common.Hash{}, c)).Big()
}

func setCounter(db StateDB, c uint64, v *big.Int) {
	db.SetState(Address, slot(kCounter, common.Hash{}, c), hashOfBig(v))
}

func addCounter(db StateDB, c uint64, d *big.Int) {
	setCounter(db, c, new(big.Int).Add(counter(db, c), d))
}

func subCounter(db StateDB, c uint64, d *big.Int) error {
	v := counter(db, c)
	if v.Cmp(d) < 0 {
		return errors.New("staking: a counter would go below zero")
	}
	setCounter(db, c, v.Sub(v, d))
	return nil
}

// Totals are the counters of the coin: bonded, in the unbonding queues, burned.
type Totals struct{ Bonded, Unbonding, Burned, Pool, Credit, Rewards, KeyRewards, Bonds *big.Int }

// ReadTotals gives the counters. The balance of the account is at least Bonded + Unbonding + Burned + Pool + Rewards + KeyRewards + Bonds (the
// coin which is set aside for the reporters and for the keys is in the account until it is claimed, and the burned coin stays in it).
func ReadTotals(db StateDB) Totals {
	return Totals{Bonded: counter(db, cBonded), Unbonding: counter(db, cUnbonding), Burned: counter(db, cBurned),
		Pool: counter(db, cPool), Credit: counter(db, cCredit), Rewards: counter(db, cRewards), KeyRewards: counter(db, cKeyRewards), Bonds: counter(db, cBonds)}
}

// Seats of a staker.
func Seats(db StateDB, staker common.Address) uint64 {
	return u64(db.GetState(Address, slot(kSeats, addrHash(staker), 0)))
}

func setSeats(db StateDB, staker common.Address, n uint64) {
	db.SetState(Address, slot(kSeats, addrHash(staker), 0), hashOfU64(n))
}

// registered tells whether the staker has bonded before (it has a sequence number: the first bond gives it one, from 1).
func registered(db StateDB, staker common.Address) bool {
	return u64(db.GetState(Address, slot(kSeq, addrHash(staker), 0))) != 0
}

// KeyOf is the consensus key of a staker (nil for a staker which never bonded).
func KeyOf(db StateDB, staker common.Address) []byte {
	if !registered(db, staker) {
		return nil
	}
	a, b := db.GetState(Address, slot(kKey, addrHash(staker), 0)), db.GetState(Address, slot(kKey, addrHash(staker), 1))
	out := make([]byte, 48)
	copy(out[:32], a[:])
	copy(out[32:], b[:16])
	return out
}

// popMessage is what the staker signs with the consensus key: the tag, the chain, the staker and the key. The staker is the
// sender of the transaction, never a field of the input.
func popMessage(chainID *big.Int, staker common.Address, key []byte) []byte {
	msg := make([]byte, 0, len(popTag)+32+20+len(key))
	msg = append(msg, popTag...)
	msg = append(msg, common.BigToHash(chainID).Bytes()...)
	msg = append(msg, staker.Bytes()...)
	return append(msg, key...)
}

// POPMessage is the message of the proof of possession of a consensus key (see popMessage): a tool which makes the proof
// signs it with the secret key (POPProof).
func POPMessage(chainID *big.Int, staker common.Address, key []byte) []byte {
	return popMessage(chainID, staker, key)
}

// Bond adds seats to a staker: value is the coin of the call, a whole number of seats. The first bond of a staker registers
// the consensus key (with its proof of possession); a further bond has none. The caller moved the coin.
func Bond(db StateDB, p *Params, staker common.Address, value *big.Int, key, pop []byte) error {
	if value == nil || value.Sign() <= 0 {
		return ErrValue
	}
	if new(big.Int).Mod(value, p.SeatSize).Sign() != 0 {
		return ErrValue
	}
	n := new(big.Int).Div(value, p.SeatSize)
	if !n.IsUint64() || n.Uint64() > MaxSeats {
		return ErrTooManySeats
	}
	seats := n.Uint64()
	if Seats(db, staker)+seats > MaxSeats {
		return ErrTooManySeats
	}
	Init(db)
	first := !registered(db, staker)
	if first {
		if len(key) != blst.BLSPubkeyLength || len(pop) != blst.BLSSignatureLength {
			return ErrKeyRequired
		}
		pub, err := blst.PublicKeyFromBytes(key)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadKey, err)
		}
		sig, err := blst.SignatureFromBytes(pop)
		if err != nil || sig.IsZero() {
			return ErrBadPOP
		}
		if !sig.POPVerify(pub, popMessage(p.ChainID, staker, key)) {
			return ErrBadPOP
		}
		owner := slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(key)), 0)
		if db.GetState(Address, owner) != (common.Hash{}) {
			return ErrKeyUsed
		}
		db.SetState(Address, owner, addrHash(staker))
		// the record of the staker
		seq := counter(db, cNextSeq).Uint64() + 1
		setCounter(db, cNextSeq, new(big.Int).SetUint64(seq))
		db.SetState(Address, slot(kSeq, addrHash(staker), 0), hashOfU64(seq))
		var a, b common.Hash
		copy(a[:], key[:32])
		copy(b[:16], key[32:])
		db.SetState(Address, slot(kKey, addrHash(staker), 0), a)
		db.SetState(Address, slot(kKey, addrHash(staker), 1), b)
		// the array of the stakers
		count := counter(db, cStakers).Uint64()
		db.SetState(Address, slot(kStaker, common.Hash{}, count), addrHash(staker))
		setCounter(db, cStakers, new(big.Int).SetUint64(count+1))
	} else if len(key) != 0 || len(pop) != 0 {
		return ErrKeyGiven
	}
	if Seats(db, staker) == 0 {
		addCounter(db, cActive, big.NewInt(1))
	}
	setSeats(db, staker, Seats(db, staker)+seats)
	addCounter(db, cBonded, value)
	return nil
}

// ActiveStakers is the number of stakers with at least one seat.
func ActiveStakers(db StateDB) uint64 { return counter(db, cActive).Uint64() }

// validCommitteeSize tells whether a committee of n members is one of a BFT chain: one member or at least four.
func validCommitteeSize(n uint64) bool { return n == 1 || n >= 4 }

// Unbond takes seats out of the committee of the next epoch: the coin goes to the unbonding queue, released at the block
// height + the unbonding period. It is refused if the staker has fewer seats, or if the stakers with seats would be
// two, three or none (the engine would not have a committee).
func Unbond(db StateDB, p *Params, staker common.Address, seats uint64, height uint64) error {
	have := Seats(db, staker)
	if seats == 0 || seats > have {
		return ErrNoSeats
	}
	active := ActiveStakers(db)
	if have == seats && !validCommitteeSize(active-1) {
		return ErrCommitteeFloor
	}
	head, tail := u64(db.GetState(Address, slot(kQueueHead, addrHash(staker), 0))), u64(db.GetState(Address, slot(kQueueTail, addrHash(staker), 0)))
	if tail-head >= MaxQueue {
		return ErrQueueFull
	}
	amount := new(big.Int).Mul(new(big.Int).SetUint64(seats), p.SeatSize)
	if err := subCounter(db, cBonded, amount); err != nil {
		return err
	}
	addCounter(db, cUnbonding, amount)
	setSeats(db, staker, have-seats)
	if have == seats {
		_ = subCounter(db, cActive, big.NewInt(1))
	}
	// the entry: the seats and the release block, one word. The coin is not released before the evidence against the keys of the staker
	// can not come any more: after the last term it has a key for (a staker which leaves with a key for the term to come stays liable).
	release := height + p.UnbondingPeriod
	if release < height { // a period which wraps is a release which never comes
		release = math.MaxUint64
	}
	var gate uint64 // the keys of terms before this one must be settled (PruneKeys) before the entry is paid: a claim in the block which
	// closes the window would otherwise outrun the chunk which holds the key, and the penalty would find no stake (only chains with rewards)
	if p.TermLength > 0 {
		if last, ok := LastKeyTerm(db, staker); ok {
			if p.MeasureOn() {
				gate = last + 1
			}
			// the first block at which the evidence is closed (a window with no end stays no end)
			if end := p.EvidenceEnd(last); end == math.MaxUint64 {
				release = math.MaxUint64
			} else if end+1 > release {
				release = end + 1
			}
		}
	}
	var w common.Hash
	binary.BigEndian.PutUint64(w[0:8], gate)
	binary.BigEndian.PutUint64(w[8:16], seats)
	binary.BigEndian.PutUint64(w[24:], release)
	db.SetState(Address, slot(kQueue, addrHash(staker), tail), w)
	db.SetState(Address, slot(kQueueTail, addrHash(staker), 0), hashOfU64(tail+1))
	return nil
}

// Claim releases the coin of the entries of the queue of the staker which are due at the height, oldest first, and returns
// it with the number of entries it took (the caller pays the coin out of the account).
func Claim(db StateDB, p *Params, staker common.Address, height uint64) (*big.Int, uint64, error) {
	head, tail := u64(db.GetState(Address, slot(kQueueHead, addrHash(staker), 0))), u64(db.GetState(Address, slot(kQueueTail, addrHash(staker), 0)))
	total := new(big.Int)
	taken := uint64(0)
	for head < tail {
		w := db.GetState(Address, slot(kQueue, addrHash(staker), head))
		release := binary.BigEndian.Uint64(w[24:])
		if release > height {
			break
		}
		if gate := binary.BigEndian.Uint64(w[0:8]); gate > 0 && KeysPruned(db) < gate {
			break // the keys of the staker are not settled yet
		}
		seats := binary.BigEndian.Uint64(w[8:16])
		total.Add(total, new(big.Int).Mul(new(big.Int).SetUint64(seats), p.SeatSize))
		db.SetState(Address, slot(kQueue, addrHash(staker), head), common.Hash{})
		head++
		taken++
	}
	reward := payReward(db, staker)
	reported := reward.Sign() > 0
	if reported && p.RewardsOn() {
		// on a chain which pays the reporter from the fees a staker which reports itself can not keep the reward and the debt: the reward pays
		// the debts of the claimer first (what is taken is burned), as the reward of its keys does
		reward = deductDebt(db, p, staker, reward)
	}
	// the reward of its active keys: backed when it was shared out (it does not draw on the pool of the reporters), and netted against what
	// the staker owes, which is burned: a staker which stays bonded can not collect rewards and keep a debt of less than a seat
	keyReward := KeyReward(db, staker)
	if keyReward.Sign() > 0 {
		db.SetState(Address, slot(kKeyReward, addrHash(staker), 0), common.Hash{})
		_ = subCounter(db, cKeyRewards, keyReward)
		reward.Add(reward, deductDebt(db, p, staker, keyReward))
	}
	if taken == 0 && reward.Sign() == 0 && keyReward.Sign() == 0 && !reported {
		return nil, 0, ErrNothingToClaim
	}
	if taken > 0 {
		db.SetState(Address, slot(kQueueHead, addrHash(staker), 0), hashOfU64(head))
		if err := subCounter(db, cUnbonding, total); err != nil {
			return nil, 0, err
		}
		// the debts which are less than a seat are paid out of what is released
		total = deductDebt(db, p, staker, total)
	}
	return total.Add(total, reward), taken, nil
}

// QueueLen is the number of entries in the unbonding queue of the staker.
func QueueLen(db StateDB, staker common.Address) uint64 {
	return u64(db.GetState(Address, slot(kQueueTail, addrHash(staker), 0))) - u64(db.GetState(Address, slot(kQueueHead, addrHash(staker), 0)))
}

// Member is a member of the committee as the staking gives it.
type Member struct {
	Address common.Address
	Seats   uint64
	Key     []byte
	Seq     uint64
}

// Stakers are all the stakers with seats, in the order of the committee: seats (most first), then the sequence of the first
// bond (the earliest first), then the address. The order does not depend on the order of the storage.
func Stakers(db StateDB) []Member {
	count := counter(db, cStakers).Uint64()
	var out []Member
	for i := uint64(0); i < count; i++ {
		addr := common.BytesToAddress(db.GetState(Address, slot(kStaker, common.Hash{}, i)).Bytes())
		seats := Seats(db, addr)
		if seats == 0 {
			continue
		}
		out = append(out, Member{Address: addr, Seats: seats, Key: KeyOf(db, addr), Seq: u64(db.GetState(Address, slot(kSeq, addrHash(addr), 0)))})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Seats != b.Seats {
			return a.Seats > b.Seats
		}
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		return bytes.Compare(a.Address[:], b.Address[:]) < 0
	})
	return out
}

// Committee is the committee for the next epoch: the stakers in the order of Stakers, the first MaxCommitteeSize of them.
func Committee(db StateDB, p *Params) []Member {
	all := Stakers(db)
	if p.MaxCommitteeSize > 0 && len(all) > p.MaxCommitteeSize {
		all = all[:p.MaxCommitteeSize]
	}
	return all
}

// Register is a staker as the genesis lists it.
type Register struct {
	Address common.Address
	Seats   uint64
	Key     []byte
	POP     []byte
}

// InitGenesis writes the stakers of the genesis into the state, checking each (the proof of possession, the enode, the key
// once). The coin is not moved here: the builder gives the account its balance, seats x seat size in all. The first
// staker has the first sequence number.
func InitGenesis(db StateDB, p *Params, stakers []Register) error {
	Init(db)
	for _, r := range stakers {
		value := new(big.Int).Mul(new(big.Int).SetUint64(r.Seats), p.SeatSize)
		if err := Bond(db, p, r.Address, value, r.Key, r.POP); err != nil {
			return fmt.Errorf("the staker %s: %w", r.Address.Hex(), err)
		}
	}
	return nil
}
