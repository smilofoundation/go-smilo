package staking

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The term keys of stage B (docs/zbft-stage-b.md): a key is registered by a proof about a note, not by a staker. It lives in the same
// tables as the keys of stage A (so the committee draw, the "used once" tables and the evidence read it the same way) with no staker:
// the staker word of its record is zero. The tables which are about a staker (the count of its keys of a term, its last key term) are
// not written.

const anonKeyTag = "ZBFT-ANONKEY-v1"

var errAnonKeyHasStaker = errors.New("staking: a stage B key has no staker")

// AnonKey is a key of a stage B registration with its two proofs.
type AnonKey struct {
	Seal    common.Address
	BLS     []byte // 48 bytes
	POP     []byte // 96 bytes, the proof of possession of the BLS key over AnonKeyMessage
	SealSig []byte // 65 bytes, the signature of the seal key over keccak(AnonKeyMessage); empty for a key of the genesis
}

// AnonKeyMessage is what both keys of a stage B key sign: the tag, the chain, the term, the seal address, the BLS key, the nullifier and
// the new commitment of the registration, and the relayer. Over the key alone, a front runner could copy the key and its proofs out of
// a pending transaction and register it with a note of its own: with the nullifier and the commitment in the message a copy needs the
// secret of the key (docs/zbft-stage-b.md, Register).
func AnonKeyMessage(chainID *big.Int, term uint64, seal common.Address, bls []byte, nullifier, newCommit common.Hash, relayer common.Address) []byte {
	msg := make([]byte, 0, len(anonKeyTag)+32+8+20+len(bls)+32+32+20)
	msg = append(msg, anonKeyTag...)
	msg = append(msg, common.BigToHash(chainID).Bytes()...)
	msg = append(msg, hashOfU64(term).Bytes()[24:]...)
	msg = append(msg, seal.Bytes()...)
	msg = append(msg, bls...)
	msg = append(msg, nullifier.Bytes()...)
	msg = append(msg, newCommit.Bytes()...)
	return append(msg, relayer.Bytes()...)
}

// anonMarker is what the table of used BLS keys holds for a stage B key: not the zero word, which is "never registered" (the staker of a
// stage A key is a non-zero address, a stage B key has none).
var anonMarker = common.BigToHash(big.NewInt(1))

// The proofs of possession which verified, by the hash of (key, proof, message): the check is a pairing (about a millisecond) and a node
// meets the same proof in the pool, in the pre-pass of a block and in the block. Only successes are kept (a failure is checked again), and
// the answer for a given (key, proof, message) never changes, so the cache only saves time.
var (
	popMu    sync.Mutex
	popCache = map[[32]byte]struct{}{}
)

const popCacheSize = 16384

func popKey(bls, pop, msg []byte) [32]byte {
	h := sha256.New()
	for _, b := range [][]byte{bls, pop, msg} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	var k [32]byte
	copy(k[:], h.Sum(nil))
	return k
}

func popVerified(bls, pop, msg []byte) bool {
	k := popKey(bls, pop, msg)
	popMu.Lock()
	defer popMu.Unlock()
	_, ok := popCache[k]
	return ok
}

func popRemember(bls, pop, msg []byte) {
	k := popKey(bls, pop, msg)
	popMu.Lock()
	defer popMu.Unlock()
	if len(popCache) >= popCacheSize {
		for old := range popCache { // a cache: any entry may go
			delete(popCache, old)
			break
		}
	}
	popCache[k] = struct{}{}
}

// checkAnonKey verifies the two proofs of a key and that neither of its keys was registered before. withSealSig is false for the genesis.
func checkAnonKey(db StateDB, p *Params, term uint64, nullifier, newCommit common.Hash, relayer common.Address, in AnonKey, withSealSig bool) error {
	if len(in.BLS) != blst.BLSPubkeyLength || len(in.POP) != blst.BLSSignatureLength || (withSealSig && len(in.SealSig) != 65) {
		return ErrBadPOP
	}
	if in.Seal == (common.Address{}) {
		return ErrSealUsed
	}
	if db.GetState(Address, slot(kSealUsed, addrHash(in.Seal), 0)) != (common.Hash{}) {
		return ErrSealUsed
	}
	if db.GetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(in.BLS)), 0)) != (common.Hash{}) {
		return ErrKeyUsed
	}
	msg := AnonKeyMessage(p.ChainID, term, in.Seal, in.BLS, nullifier, newCommit, relayer)
	// the signature of the seal key goes first: a recovery of a secp256k1 key is cheaper than the pairing of the proof of possession
	if withSealSig {
		pk, err := crypto.SigToPub(crypto.Keccak256(msg), in.SealSig)
		if err != nil || crypto.PubkeyToAddress(*pk) != in.Seal {
			return ErrBadSealSig
		}
	}
	if !popVerified(in.BLS, in.POP, msg) {
		pub, err := blst.PublicKeyFromBytes(in.BLS)
		if err != nil {
			return ErrBadKey
		}
		sig, err := blst.SignatureFromBytes(in.POP)
		if err != nil || sig.IsZero() {
			return ErrBadPOP
		}
		if !sig.POPVerify(pub, msg) {
			return ErrBadPOP
		}
		popRemember(in.BLS, in.POP, msg)
	}
	return nil
}

// addAnonKey writes a stage B key: the same slots as addTermKey, with the staker word zero and the marker in the table of used keys.
func addAnonKey(db StateDB, term uint64, seal common.Address, bls []byte) {
	s := addrHash(seal)
	db.SetState(Address, slot(kSealUsed, s, 0), hashOfU64(1))
	db.SetState(Address, slot(kSealInfo, s, 0), common.Hash{})
	db.SetState(Address, slot(kSealInfo, s, 1), hashOfU64(term))
	var a, b common.Hash
	copy(a[:], bls[:32])
	copy(b[:16], bls[32:])
	db.SetState(Address, slot(kSealInfo, s, 2), a)
	db.SetState(Address, slot(kSealInfo, s, 3), b)
	db.SetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(bls)), 0), anonMarker)
	n := termCount(db, term)
	db.SetState(Address, slot(kTermList, hashOfU64(term), n), s)
	db.SetState(Address, slot(kTermCount, common.Hash{}, term), hashOfU64(n+1))
}

// RegistrationWindow is the rule of the term of a registration (stage A and B): the term is the one after the term of the block, the
// registration closes TermFreeze blocks before the term starts, and never once the seed of the first epoch of the term is made.
func RegistrationWindow(db StateDB, p *Params, term, height uint64) error {
	if p.TermLength == 0 {
		return ErrTermLength
	}
	if term != p.TermOf(height)+1 {
		return ErrTermNotNext
	}
	start := p.TermStart(term)
	if height+p.TermFreeze >= start {
		return ErrTermClosed
	}
	if _, known := SeedOf(db, p.EpochOf(start)); known {
		return ErrTermClosed
	}
	return nil
}

// RegisterAnonKey registers the key of a stage B registration for the term (the window is checked by the caller with
// RegistrationWindow): both proofs hold over AnonKeyMessage, neither key was registered before. It writes nothing when it refuses.
func RegisterAnonKey(db StateDB, p *Params, term uint64, nullifier, newCommit common.Hash, relayer common.Address, in AnonKey) error {
	if !p.StageB {
		return errAnonKeyHasStaker
	}
	if err := checkAnonKey(db, p, term, nullifier, newCommit, relayer, in, true); err != nil {
		return fmt.Errorf("the key of %s: %w", in.Seal.Hex(), err)
	}
	Init(db)
	addAnonKey(db, term, in.Seal, in.BLS)
	return nil
}

// InitGenesisAnonKey writes a key of the term 0 of a genesis note: the proof of possession over AnonKeyMessage with the nullifier and the
// relayer zero and the commitment of the note (the genesis is trusted: no signature of the seal key).
func InitGenesisAnonKey(db StateDB, p *Params, newCommit common.Hash, in AnonKey) error {
	if !p.StageB {
		return errAnonKeyHasStaker
	}
	if err := checkAnonKey(db, p, 0, common.Hash{}, newCommit, common.Address{}, in, false); err != nil {
		return fmt.Errorf("the key of %s: %w", in.Seal.Hex(), err)
	}
	Init(db)
	addAnonKey(db, 0, in.Seal, in.BLS)
	return nil
}
