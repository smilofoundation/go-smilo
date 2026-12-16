package stageb

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
)

// What the chain itself computes for the operations: the domain constant, the rho of a deposit, the counters, and the reading of a
// verifying key from one blob (the form the genesis holds it in).

// DomDomain is the tag of the hash which gives the domain of the chain: h(11, chain id).
const DomDomain = 11

const (
	kLive     = 9  // 0 -> L, the live seat notes (deposits + bonds - exits)
	kShielded = 10 // 0 -> the coin the notes may take out: deposits minus what unshield and the fees of the relayers took out
)

// Domain is the one constant of the chain which every nullifier uses: h(11, chain id). A chain id which is not below the order of the
// field has none (the genesis is refused).
func Domain(chainID *big.Int) (fr.Element, error) {
	var e fr.Element
	if chainID == nil || chainID.Sign() <= 0 {
		return e, errors.New("stageb: the chain id is needed for the domain")
	}
	if chainID.Cmp(fr.Modulus()) >= 0 {
		return e, errors.New("stageb: the chain id is not below the order of the field")
	}
	e.SetBigInt(chainID)
	return Hash(fromSmall(DomDomain), e), nil
}

// DepositRho is the rho of the note of a deposit: h(9, origin, nonce of the transaction, index of the deposit in the transaction).
// The sender knows all three before it proves. The origin and not the sender (a contract sender has a nonce of its own which does not
// change between calls) and the nonce of the transaction and not the one of the state (an account with a delegation changes its state
// nonce before the call).
func DepositRho(origin common.Address, nonce, index uint64) fr.Element {
	var o fr.Element
	o.SetBytes(origin[:])
	return Hash(fromSmall(DomDeposit), o, fromSmall(nonce), fromSmall(index))
}

// ParseVerifyingKey reads a key from one blob: alpha (G1), beta, gamma, delta (G2), then one G1 point for the constant one and one for
// each public input. The number of public inputs follows from the length.
func ParseVerifyingKey(blob []byte) (*VerifyingKey, error) {
	head := g1Size + 3*g2Size
	if len(blob) < head+g1Size || (len(blob)-head)%g1Size != 0 {
		return nil, fmt.Errorf("stageb: a verifying key is %d bytes and 64 more for each public input (it has %d)", head+g1Size, len(blob))
	}
	var k [][]byte
	for off := head; off < len(blob); off += g1Size {
		k = append(k, blob[off:off+g1Size])
	}
	return NewVerifyingKey(blob[:g1Size], blob[g1Size:g1Size+g2Size], blob[g1Size+g2Size:g1Size+2*g2Size], blob[g1Size+2*g2Size:head], k)
}

// Counters are the numbers the operations keep in the reserved account: L, the live seat notes, and the Shielded coin.
type Counters struct{ s Storage }

// NewCounters opens the counters in a storage.
func NewCounters(s Storage) Counters { return Counters{s} }

var (
	ErrUnderflow = errors.New("stageb: a counter would go below zero")
	ErrOverflow  = errors.New("stageb: a counter would pass 2^96")
)

// Live is L, the number of live seat notes.
func (c Counters) Live() uint64 { return u64(c.s.Get(slot(kLive, common.Hash{}, 0))) }

// SetLive writes L.
func (c Counters) SetLive(n uint64) { c.s.Set(slot(kLive, common.Hash{}, 0), hashOfU64(n)) }

// Shielded is the coin which the notes may still take out (the turnstile): a deposit adds a seat, unshield and the fees take out.
func (c Counters) Shielded() *big.Int { return c.s.Get(slot(kShielded, common.Hash{}, 0)).Big() }

// AddShielded adds to Shielded.
func (c Counters) AddShielded(d *big.Int) error {
	if d.Sign() < 0 {
		return ErrUnderflow
	}
	v := new(big.Int).Add(c.Shielded(), d)
	if v.BitLen() > 96 {
		return ErrOverflow
	}
	c.s.Set(slot(kShielded, common.Hash{}, 0), common.BigToHash(v))
	return nil
}

// SubShielded takes from Shielded, never below zero.
func (c Counters) SubShielded(d *big.Int) error {
	if d.Sign() < 0 {
		return ErrOverflow
	}
	cur := c.Shielded()
	if cur.Cmp(d) < 0 {
		return ErrUnderflow
	}
	c.s.Set(slot(kShielded, common.Hash{}, 0), common.BigToHash(cur.Sub(cur, d)))
	return nil
}
