package staking

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The beacon (issue 252): the seed of the draw of an epoch is made from the reveals of the members of the committee two epochs before.
// A reveal is the BLS signature of the term key of a member on a message which names the chain, the epoch and the seed of the epoch:
// one key has one signature on one message, so the member cannot choose it, grind it or change it; it can reveal it or not. The
// signatures of the members in the order of their index are hashed with the seed before into the seed of the epoch two ahead.
//
// A member reveals in its own window of the epoch: the blocks are cut in as many windows as the committee has members, member i has
// the i-th, so the members reveal in a known order and one which waits for the others past its window has missed. Any proposer of a block
// of the window can carry the reveal in the header. A miss is a debt of SlashRevealBps of the stake of the staker, and three misses in a
// row jail the staker for the next term (it is out of the draw). What is left to a member is one bit, to reveal or to lose the fine;
// the last member of an epoch, who sees the others, has that bit with the knowledge of both seeds, which is the residual bias of this
// design (the cost is the fine).

const (
	revealTag = "ZBFT-REVEAL-v1"
	seedTagV2 = "ZBFT-SEED-v2"

	kReveal    = 21 // (epoch, index) -> keccak of the signature
	kMissed    = 22 // seal address -> the misses in a row
	kRecovered = 24 // epoch -> 1 if a recovery fork began in it (kind 23 is the seed)

	// MissLimit is the misses in a row after which the staker is out of the draw for the next term.
	MissLimit = 3
)

var (
	ErrRevealIndex    = errors.New("staking: no such member in the committee")
	ErrRevealWindow   = errors.New("staking: the reveal is not in the window of the member")
	ErrRevealRecorded = errors.New("staking: the member revealed already")
	ErrRevealSig      = errors.New("staking: the reveal does not verify")
	ErrRevealSeed     = errors.New("staking: the seed of the epoch is not known")
)

// RevealInput is the message the members sign for an epoch.
func RevealInput(chainID *big.Int, epoch uint64, seed draw.Seed) common.Hash {
	return crypto.Keccak256Hash([]byte(revealTag), common.BigToHash(chainID).Bytes(), hashOfU64(epoch).Bytes(), seed[:])
}

// RevealWindow is the member whose window holds the block of an epoch of `period` blocks with `n` members: the blocks are cut in n
// windows of period/n blocks, the last one takes the rest.
func RevealWindow(period, height uint64, n int) (uint64, bool) {
	if n <= 0 || period == 0 || height == 0 {
		return 0, false
	}
	w := period / uint64(n)
	if w == 0 {
		w = 1
	}
	idx := ((height - 1) % period) / w
	if idx >= uint64(n) {
		idx = uint64(n) - 1
	}
	return idx, true
}

// RevealOf is the hash of the signature the member revealed in the epoch (false if it did not).
func RevealOf(db StateDB, epoch, index uint64) (common.Hash, bool) {
	h := db.GetState(Address, slot(kReveal, hashOfU64(epoch), index))
	return h, h != (common.Hash{})
}

// StartRecovery is called at the block where a recovery fork begins, in the epoch of the block: the reveals recorded so far were made by
// the members of the committee which is gone (indexes of that committee), so they are cleared, and the epoch is marked: its members can
// reveal only in the windows which are left (the windows of the new committee are cut over the whole epoch), so none is fined for a window
// which closed before the fork. The reveals made from now on count in the seed.
func StartRecovery(db StateDB, p *Params, epoch uint64) {
	Init(db)
	for i := uint64(0); i < p.EpochPeriod; i++ {
		if _, ok := RevealOf(db, epoch, i); ok {
			db.SetState(Address, slot(kReveal, hashOfU64(epoch), i), common.Hash{})
		}
	}
	db.SetState(Address, slot(kRecovered, common.Hash{}, epoch), hashOfU64(1))
}

// Recovered says whether a recovery fork began in the epoch.
func Recovered(db StateDB, epoch uint64) bool {
	return db.GetState(Address, slot(kRecovered, common.Hash{}, epoch)) != (common.Hash{})
}

// BeaconMember is a member of a committee of an epoch, by index.
type BeaconMember struct {
	Seal common.Address
	BLS  []byte
}

// CheckReveal verifies the reveal of a member in a block of the epoch: the index is a member, the block is in its window, it did not reveal
// before, and the signature is the one of its key on the message of the epoch (the seed of the epoch is in the state).
func CheckReveal(db StateDB, p *Params, epoch, height, index uint64, sig []byte, members []BeaconMember) error {
	if index >= uint64(len(members)) {
		return ErrRevealIndex
	}
	if w, ok := RevealWindow(p.EpochPeriod, height, len(members)); !ok || w != index {
		return ErrRevealWindow
	}
	if _, done := RevealOf(db, epoch, index); done {
		return ErrRevealRecorded
	}
	return CheckRevealSig(db, p, epoch, index, sig, members)
}

// CheckRevealSig verifies the signature of a reveal alone (the window and the record are not looked at): a node which gets a reveal
// before the window of the member opens keeps it for when it does.
func CheckRevealSig(db StateDB, p *Params, epoch, index uint64, sig []byte, members []BeaconMember) error {
	if index >= uint64(len(members)) {
		return ErrRevealIndex
	}
	seed, ok := SeedOf(db, epoch)
	if !ok {
		return ErrRevealSeed
	}
	pub, err := blst.PublicKeyFromBytes(members[index].BLS)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadKey, err)
	}
	s, err := blst.SignatureFromBytes(sig)
	if err != nil || s.IsZero() {
		return ErrRevealSig
	}
	in := RevealInput(p.ChainID, epoch, seed)
	if !s.Verify(pub, in[:], false) {
		return ErrRevealSig
	}
	return nil
}

// RecordReveal keeps the reveal of a member (after CheckReveal): the hash of the signature.
func RecordReveal(db StateDB, epoch, index uint64, sig []byte) {
	Init(db)
	db.SetState(Address, slot(kReveal, hashOfU64(epoch), index), crypto.Keccak256Hash(sig))
}

func missed(db StateDB, seal common.Address) uint64 {
	return u64(db.GetState(Address, slot(kMissed, addrHash(seal), 0)))
}

// Missed is the number of misses in a row of a key.
func Missed(db StateDB, seal common.Address) uint64 { return missed(db, seal) }

// seedWith is the seed of the epoch two ahead: with no reveal it is the fallback (a function of the seed before and of the epoch); with
// some, the hashes of the signatures in the order of the index are mixed in.
func seedWith(prev draw.Seed, epoch uint64, reveals []common.Hash, indexes []uint64) draw.Seed {
	if len(reveals) == 0 {
		return FallbackSeed(prev, epoch)
	}
	var buf bytes.Buffer
	buf.WriteString(seedTagV2)
	buf.Write(prev[:])
	buf.Write(hashOfU64(epoch).Bytes())
	for i, r := range reveals {
		buf.Write(hashOfU64(indexes[i]).Bytes())
		buf.Write(r.Bytes())
	}
	return draw.Seed(crypto.Keccak256Hash(buf.Bytes()))
}

// EndEpoch is called at the last block of an epoch with the committee of that epoch (by index): it makes the seed of the epoch two ahead
// from the reveals, and punishes the members who did not reveal. endHeight is the last block of the epoch. The reveals of the epoch are
// deleted from the state once they are in the seed (a finished epoch keeps no reveal: its seed is what is left of them).
func EndEpoch(db StateDB, p *Params, epoch, endHeight uint64, members []BeaconMember) {
	// once only: the seed of the epoch two ahead is the mark that the epoch has ended (a block applied twice punishes once)
	if _, done := SeedOf(db, epoch+2); done {
		return
	}
	prev, ok := SeedOf(db, epoch+1)
	if !ok {
		return
	}
	var hashes []common.Hash
	var indexes []uint64
	recovered := Recovered(db, epoch)
	for i := range members {
		if uint64(i) >= p.EpochPeriod {
			// a committee larger than the epoch has no window for the members past the length of the epoch: they could not reveal, so
			// they are neither fined nor counted
			continue
		}
		h, ok := RevealOf(db, epoch, uint64(i))
		if ok {
			// the seed keeps what the reveal gave: the record has done its work, and the state does not grow with the epochs
			db.SetState(Address, slot(kReveal, hashOfU64(epoch), uint64(i)), common.Hash{})
			hashes = append(hashes, h)
			indexes = append(indexes, uint64(i))
			if missed(db, members[i].Seal) != 0 {
				db.SetState(Address, slot(kMissed, addrHash(members[i].Seal), 0), common.Hash{})
			}
			continue
		}
		if recovered {
			continue // its window closed before the fork, or the committee is not the one the epoch began with: no fine, no miss
		}
		key, registered := SealOwner(db, members[i].Seal)
		n := missed(db, members[i].Seal) + 1
		db.SetState(Address, slot(kMissed, addrHash(members[i].Seal), 0), hashOfU64(n))
		if !registered {
			continue
		}
		if p.StageB {
			// no staker to fine or jail (the zero address would take every key of the stage out of the draw): the misses of the key in its
			// term are counted, and the settlement adds them to the rate of its verdict
			db.SetState(Address, slot(kMissTotal, addrHash(members[i].Seal), 0), hashOfU64(MissedInTerm(db, members[i].Seal)+1))
			continue
		}
		AddDebt(db, p, key.Staker, debtReveal, penaltyOf(Stake(db, p, key.Staker), p.SlashRevealBps))
		if n >= MissLimit {
			jail(db, key.Staker, p.TermOf(endHeight)+p.JailTerms)
		}
	}
	setSeed(db, epoch+2, seedWith(prev, epoch, hashes, indexes))
}
