package staking

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The rotation of a stage B chain (docs/zbft-stage-b.md, "Rotation and censorship"). The keys of a term are registered by proofs about
// notes, and the chain cannot see how many seats there are behind them, only how many keys (r) and how many live seat notes (L). When the
// registration for a term closes, the chain decides once whether those keys become the committee of the term:
//
//	accepted  iff  r >= MinCommittee  and  10000 * r >= rotation-bps * L        (integers)
//
// The decision is kept as a flag of the term. A term which is not accepted has no committee: the chain stops at the last block of the
// term before it, until a recovery fork names the keys (NameKeys), which sets the flag. The term 0 is accepted by definition (the genesis).

const (
	kRotation   = 47 // term -> 0 undecided, 1 accepted, 2 refused
	kNamedCount = 48 // term -> the number of keys a recovery fork named for it
	kNamedList  = 49 // (term, i) -> seal address
	kNamed      = 50 // seal address -> the term plus one it was named for
	kMissTotal  = 51 // seal address -> the reveals it missed in its term (stage B: they enter the rate of its verdict)
)

// The state of the rotation of a term.
const (
	RotationUndecided uint8 = 0
	RotationAccepted  uint8 = 1
	RotationRefused   uint8 = 2
)

var (
	// ErrRotationRefused is what the committee of a term says when the rotation to it was refused: the chain stops.
	ErrRotationRefused = errors.New("staking: the rotation of the term was refused (too few keys registered for the live seats)")
	// ErrRotationUndecided is a state which the config forbids (the registration closes at least two epochs before the term, and the rotation
	// is decided at the close): a block which meets it is not valid.
	ErrRotationUndecided = errors.New("staking: the rotation of the term is not decided")
	// ErrFork is a recovery fork which cannot be applied to the state (its block is not valid, on every node alike).
	ErrFork = errors.New("staking: the recovery fork cannot name its keys")
)

// RotationOf is the state of the rotation to a term (RotationAccepted for the term 0).
func RotationOf(db StateDB, term uint64) uint8 {
	if term == 0 {
		return RotationAccepted
	}
	return uint8(u64(db.GetState(Address, slot(kRotation, common.Hash{}, term))))
}

func setRotation(db StateDB, term uint64, state uint8) {
	db.SetState(Address, slot(kRotation, common.Hash{}, term), hashOfU64(uint64(state)))
}

// RotationAccepts is the rule: r keys registered for the live seats l, with the rotation-bps of the chain (a product of two numbers
// below 2^32 and one below 2^14 does not overflow; a larger r or l is not accepted).
func RotationAccepts(r, l, bps uint64) bool {
	if r < params.StageBMinCommittee || r >= 1<<40 || l >= 1<<40 {
		return false
	}
	return 10000*r >= bps*l
}

// DecideRotation decides the rotation to the next term, once: it is called at the end of every block of a stage B chain, `live` being the
// live seat notes after the transactions of the block. The decision is taken at the first block after which a registration for the term
// is no longer possible (RegistrationWindow at the next block says so: the freeze, or the seed of the first epoch of the term), from the state
// of that block, so every node gets the same answer. It returns the term, whether it decided now, and whether it accepted.
func DecideRotation(db StateDB, p *Params, height, live uint64) (term uint64, decided, accepted bool) {
	if !p.StageB || p.TermLength == 0 {
		return 0, false, false
	}
	term = p.TermOf(height) + 1
	if RotationOf(db, term) != RotationUndecided {
		return term, false, false
	}
	if RegistrationWindow(db, p, term, height+1) == nil {
		return term, false, false // a registration can still be in the next block
	}
	accepted = RotationAccepts(termCount(db, term), live, p.StageBConfig.RotationBpsOrDefault())
	Init(db)
	if accepted {
		setRotation(db, term, RotationAccepted)
	} else {
		setRotation(db, term, RotationRefused)
	}
	return term, true, accepted
}

// NamedCount is how many keys a recovery fork named for the term (0: none, the committee is drawn from all its keys).
func NamedCount(db StateDB, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kNamedCount, common.Hash{}, term)))
}

// IsNamed says whether a recovery fork named the key for the term.
func IsNamed(db StateDB, seal common.Address, term uint64) bool {
	return u64(db.GetState(Address, slot(kNamed, addrHash(seal), 0))) == term+1
}

// NamedKey is a key of a recovery fork.
type NamedKey struct {
	Seal common.Address
	BLS  []byte // 48 bytes
}

// NameKeys applies a recovery fork to the term: the keys it lists are the keys of the term for every later epoch (the committee is drawn
// from them), the rotation to the term is accepted, and the keys of the term which are registered and not named are neutral in the
// settlement. A key is either registered for the term with the same BLS key (it is named as it is) or new (neither of its keys was ever
// used: it is registered for the term here, without the proofs of a registration, because the fork is a config of the operators); a key
// registered for another term, with another BLS key, or listed twice, is an error and the block of the fork is not valid. A second fork for
// the same term replaces the first list. The state is not changed when an error is returned.
func NameKeys(db StateDB, p *Params, term uint64, keys []NamedKey) error {
	if !p.StageB {
		return fmt.Errorf("%w: the chain is not stage B", ErrFork)
	}
	if n := len(keys); n != 1 && n < params.StageBMinCommittee {
		return fmt.Errorf("%w: %d keys, a BFT network needs one or at least four", ErrFork, n)
	}
	seen := map[common.Address]bool{}
	bls := map[string]bool{}
	for _, k := range keys {
		if seen[k.Seal] || bls[string(k.BLS)] || k.Seal == (common.Address{}) || len(k.BLS) != blst.BLSPubkeyLength {
			return fmt.Errorf("%w: the key %s is listed twice, is the zero address or has a BLS key of the wrong size", ErrFork, k.Seal.Hex())
		}
		seen[k.Seal], bls[string(k.BLS)] = true, true
		if _, err := blst.PublicKeyFromBytes(k.BLS); err != nil {
			return fmt.Errorf("%w: the key %s is not a BLS public key: %v", ErrFork, k.Seal.Hex(), err)
		}
		if known, ok := SealOwner(db, k.Seal); ok {
			if known.Term != term || string(known.BLS) != string(k.BLS) {
				return fmt.Errorf("%w: the key %s is registered for the term %d with another BLS key or for another term", ErrFork, k.Seal.Hex(), known.Term)
			}
			continue
		}
		if db.GetState(Address, slot(kSealUsed, addrHash(k.Seal), 0)) != (common.Hash{}) {
			return fmt.Errorf("%w: the seal address %s was registered before", ErrFork, k.Seal.Hex())
		}
		if db.GetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(k.BLS)), 0)) != (common.Hash{}) {
			return fmt.Errorf("%w: the BLS key of %s was registered before", ErrFork, k.Seal.Hex())
		}
	}
	Init(db)
	// the list of an earlier fork for the term goes
	for i, n := uint64(0), NamedCount(db, term); i < n; i++ {
		old := common.BytesToAddress(db.GetState(Address, slot(kNamedList, hashOfU64(term), i)).Bytes())
		db.SetState(Address, slot(kNamed, addrHash(old), 0), common.Hash{})
		db.SetState(Address, slot(kNamedList, hashOfU64(term), i), common.Hash{})
	}
	for i, k := range keys {
		if _, ok := SealOwner(db, k.Seal); !ok {
			addAnonKey(db, term, k.Seal, k.BLS)
		}
		db.SetState(Address, slot(kNamed, addrHash(k.Seal), 0), hashOfU64(term+1))
		db.SetState(Address, slot(kNamedList, hashOfU64(term), uint64(i)), addrHash(k.Seal))
	}
	db.SetState(Address, slot(kNamedCount, common.Hash{}, term), hashOfU64(uint64(len(keys))))
	setRotation(db, term, RotationAccepted)
	return nil
}

// clearNames deletes the names of a term with its settlement (the list, the marks, the count).
func clearNames(db StateDB, term uint64) {
	n := NamedCount(db, term)
	for i := uint64(0); i < n; i++ {
		seal := common.BytesToAddress(db.GetState(Address, slot(kNamedList, hashOfU64(term), i)).Bytes())
		db.SetState(Address, slot(kNamed, addrHash(seal), 0), common.Hash{})
		db.SetState(Address, slot(kNamedList, hashOfU64(term), i), common.Hash{})
	}
	if n > 0 {
		db.SetState(Address, slot(kNamedCount, common.Hash{}, term), common.Hash{})
	}
}

// CommitteeKeys are the keys the committee of a term is drawn from: the keys a recovery fork named, in the order of the fork, if it named
// any, else every key registered for the term in the order of registration.
func CommitteeKeys(db StateDB, term uint64) []TermKey {
	n := NamedCount(db, term)
	if n == 0 {
		return TermKeys(db, term)
	}
	out := make([]TermKey, 0, n)
	for i := uint64(0); i < n; i++ {
		seal := common.BytesToAddress(db.GetState(Address, slot(kNamedList, hashOfU64(term), i)).Bytes())
		if k, ok := SealOwner(db, seal); ok {
			out = append(out, k)
		}
	}
	return out
}

// MissedInTerm is the reveals a stage B key missed in its term (they are added to the rate of its verdict).
func MissedInTerm(db StateDB, seal common.Address) uint64 {
	return u64(db.GetState(Address, slot(kMissTotal, addrHash(seal), 0)))
}
