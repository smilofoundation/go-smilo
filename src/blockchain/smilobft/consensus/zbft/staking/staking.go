// Package staking is the native staking of ZBFT (issue 252): seats of one size bonded with the native coin, kept in the
// storage of one reserved account, with no contract, no operator key and no mint. The functions work on a state
// (storage and the nonce of the reserved account) and know nothing of the EVM: the precompile of the node moves the coin
// and calls them, the engine reads the committee from them at the end of an epoch, and the genesis builder fills them.
//
// What the state holds (all keys are hashes of a tag and a record, nothing is iterated from a map):
//   - the counters: coin bonded, coin in the unbonding queues, coin burned (a slash, later), the number of stakers, the
//     number of stakers with seats, the sequence of the next staker;
//   - an array of the stakers in the order of their first bond;
//   - for each staker: its seats, its sequence number, its consensus key (BLS, 48 bytes), its enode, and a queue of the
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
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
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
	// NoEnode is a chain whose consensus messages travel on the engine channel (transport "engine"): the chain does not know where a
	// staker is, a bond must carry no enode and none is kept.
	NoEnode bool
	// TermLength is the blocks of a term (0: no terms, the committee is made of the stakers as before). TermFreeze is how many blocks
	// before the start of a term the registration of its keys closes (the seed of its first epoch is known from then on).
	TermLength uint64
	TermFreeze uint64
	// EpochPeriod is the blocks of an epoch (the committee is drawn for each epoch).
	EpochPeriod uint64
	// The penalties (basis points of the stake), the reporter's share of an equivocation penalty, and the terms a guilty staker is jailed.
	SlashEquivocationBps, SlashRevealBps, ReporterShareBps, JailTerms uint64
	// RecoveryBlocks are the blocks of the recovery forks of the chain: the messages signed at such a height by the old committee and by
	// the committee of the fork are no evidence against each other (the same keys sign again at the same height and round).
	RecoveryBlocks []uint64
}

// Limits.
const (
	// MaxEnodeSize bounds the enode which a staker registers.
	MaxEnodeSize = 1024
	// MaxSeats bounds the seats of one staker (and keeps a seat count in 32 bits).
	MaxSeats = 1 << 32
	// MaxQueue bounds the entries of the unbonding queue of one staker: a claim walks them.
	MaxQueue = 64
)

var (
	ErrValue          = errors.New("staking: the value is not a whole number of seats")
	ErrNoSeats        = errors.New("staking: no such seats")
	ErrKeyUsed        = errors.New("staking: the consensus key is registered by another staker")
	ErrKeyRequired    = errors.New("staking: the first bond needs a consensus key, a proof of possession and an enode")
	ErrKeyGiven       = errors.New("staking: the staker has a key already: no key, proof or enode with a further bond")
	ErrBadKey         = errors.New("staking: the consensus key is not a valid BLS public key")
	ErrBadPOP         = errors.New("staking: the proof of possession does not hold")
	ErrEnodeGiven     = errors.New("staking: this chain keeps no enode of a staker (the consensus messages travel on the engine channel): bond without one")
	ErrBadEnode       = errors.New("staking: the enode is not valid (an IP address, and the acn endpoint, are needed)")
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
	kEnode     = 6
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
	cPool   // coin set aside for the reporters of equivocations (a share of the burned penalties)
	cCredit // the rewards the reporters have earned and not claimed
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
type Totals struct{ Bonded, Unbonding, Burned *big.Int }

// ReadTotals gives the counters. The balance of the account is at least Bonded + Unbonding.
func ReadTotals(db StateDB) Totals {
	return Totals{Bonded: counter(db, cBonded), Unbonding: counter(db, cUnbonding), Burned: counter(db, cBurned)}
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

// EnodeOf is the enode a staker registered.
func EnodeOf(db StateDB, staker common.Address) string {
	if !registered(db, staker) {
		return ""
	}
	n := u64(db.GetState(Address, slot(kEnode, addrHash(staker), 0)))
	if n == 0 || n > MaxEnodeSize {
		return ""
	}
	out := make([]byte, 0, n)
	for i := uint64(0); i*32 < n; i++ {
		w := db.GetState(Address, slot(kEnode, addrHash(staker), i+1))
		out = append(out, w[:]...)
	}
	return string(out[:n])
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

// CheckEnode validates an enode the way the chain does: no host name, the acn endpoint, a bounded size.
func CheckEnode(s string) error {
	if len(s) == 0 || len(s) > MaxEnodeSize {
		return ErrBadEnode
	}
	if _, err := enode.ParseACNV4NoResolve(s); err != nil {
		return fmt.Errorf("%w: %v", ErrBadEnode, err)
	}
	return nil
}

// Bond adds seats to a staker: value is the coin of the call, a whole number of seats. The first bond of a staker registers
// the consensus key (with its proof of possession) and the enode; a further bond has none of them. The caller moved the coin.
func Bond(db StateDB, p *Params, staker common.Address, value *big.Int, key, pop []byte, enodeURL string) error {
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
		if len(key) != blst.BLSPubkeyLength || len(pop) != blst.BLSSignatureLength || (enodeURL == "" && !p.NoEnode) {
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
		if p.NoEnode {
			if enodeURL != "" {
				return ErrEnodeGiven
			}
		} else if err := CheckEnode(enodeURL); err != nil {
			return err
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
		db.SetState(Address, slot(kEnode, addrHash(staker), 0), hashOfU64(uint64(len(enodeURL))))
		raw := []byte(enodeURL)
		for i := 0; i*32 < len(raw); i++ {
			var w common.Hash
			copy(w[:], raw[i*32:])
			db.SetState(Address, slot(kEnode, addrHash(staker), uint64(i)+1), w)
		}
		// the array of the stakers
		count := counter(db, cStakers).Uint64()
		db.SetState(Address, slot(kStaker, common.Hash{}, count), addrHash(staker))
		setCounter(db, cStakers, new(big.Int).SetUint64(count+1))
	} else if len(key) != 0 || len(pop) != 0 || enodeURL != "" {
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
	// the entry: the seats and the release block, one word
	var w common.Hash
	binary.BigEndian.PutUint64(w[8:16], seats)
	binary.BigEndian.PutUint64(w[24:], height+p.UnbondingPeriod)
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
		seats := binary.BigEndian.Uint64(w[8:16])
		total.Add(total, new(big.Int).Mul(new(big.Int).SetUint64(seats), p.SeatSize))
		db.SetState(Address, slot(kQueue, addrHash(staker), head), common.Hash{})
		head++
		taken++
	}
	reward := payReward(db, staker)
	if taken == 0 && reward.Sign() == 0 {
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
	Enode   string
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
		out = append(out, Member{Address: addr, Seats: seats, Key: KeyOf(db, addr), Enode: EnodeOf(db, addr), Seq: u64(db.GetState(Address, slot(kSeq, addrHash(addr), 0)))})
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
	Enode   string
}

// InitGenesis writes the stakers of the genesis into the state, checking each (the proof of possession, the enode, the key
// once). The coin is not moved here: the builder gives the account its balance, seats x seat size in all. The first
// staker has the first sequence number.
func InitGenesis(db StateDB, p *Params, stakers []Register) error {
	Init(db)
	for _, r := range stakers {
		value := new(big.Int).Mul(new(big.Int).SetUint64(r.Seats), p.SeatSize)
		if err := Bond(db, p, r.Address, value, r.Key, r.POP, r.Enode); err != nil {
			return fmt.Errorf("the staker %s: %w", r.Address.Hex(), err)
		}
	}
	return nil
}
