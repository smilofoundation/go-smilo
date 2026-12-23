// Package blscert is the BLS certificates of HotStuff: a quorum of signatures of one message as one signature and a bitmap.
//
// Every validator signs the same message, so the check of a certificate is one pairing. That is safe only for keys whose
// holders proved that they hold them (Prove, CheckKey): else a key could be chosen to cancel the keys of others.
package blscert

import (
	"errors"
	"fmt"
	"math/big"
	"math/bits"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

var (
	ErrProof       = errors.New("the BLS key has no valid proof of possession")
	ErrCertificate = errors.New("invalid BLS certificate")
)

// Domain names the chain: what is signed for one chain is not a signature of another.
func Domain(chainID *big.Int, genesis common.Hash) common.Hash {
	return crypto.Keccak256Hash([]byte("go-smilo HotStuff BLS"), common.BigToHash(chainID).Bytes(), genesis.Bytes())
}

// DomainFor is the domain of another engine which uses the certificates of this package (the chained engines, consensus/jcert):
// what is signed for one engine of a chain is not a signature of another engine, or of HotStuff.
func DomainFor(label string, chainID *big.Int, genesis common.Hash) common.Hash {
	return crypto.Keccak256Hash([]byte("go-smilo BLS "+label), common.BigToHash(chainID).Bytes(), genesis.Bytes())
}

// Message is what a validator signs for data of the chain of the domain.
func Message(domain common.Hash, data []byte) []byte {
	return crypto.Keccak256(domain.Bytes(), data)
}

// proofMessage is what a proof of possession signs: the key, for the validator, on the chain.
func proofMessage(chainID *big.Int, validator common.Address, key []byte) []byte {
	return crypto.Keccak256([]byte("go-smilo HotStuff BLS key"), common.BigToHash(chainID).Bytes(), validator.Bytes(), key)
}

// Prove is the public key of the secret key and the proof that the validator of the chain holds it.
func Prove(chainID *big.Int, validator common.Address, secret blst.SecretKey) (key, proof []byte) {
	key = secret.PublicKey().Marshal()
	return key, secret.POPProof(proofMessage(chainID, validator, key)).Marshal()
}

// CheckKey checks a key and its proof for the validator of the chain.
func CheckKey(chainID *big.Int, validator common.Address, key, proof []byte) (blst.PublicKey, error) {
	public, err := blst.PublicKeyFromBytes(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	signature, err := blst.SignatureFromBytes(proof)
	if err != nil || !signature.POPVerify(public, proofMessage(chainID, validator, key)) {
		return nil, ErrProof
	}
	return public, nil
}

// Verify checks the signature of one validator.
func Verify(key blst.PublicKey, message, signature []byte) error {
	s, err := blst.SignatureFromBytes(signature)
	if err != nil || !s.Verify(key, message, false) {
		return ErrCertificate
	}
	return nil
}

// Aggregate is the certificate of the signatures: order is the validators of the certificate, bit i of the bitmap is
// order[i]. A signature of an address which is not in order is an error.
func Aggregate(order []common.Address, signatures map[common.Address][]byte) (aggregate, bitmap []byte, err error) {
	bitmap = make([]byte, (len(order)+7)/8)
	parts := make([]blst.Signature, 0, len(signatures))
	for i, address := range order {
		raw, ok := signatures[address]
		if !ok {
			continue
		}
		s, err := blst.SignatureFromBytes(raw)
		if err != nil {
			return nil, nil, err
		}
		parts = append(parts, s)
		bitmap[i/8] |= 1 << (i % 8)
	}
	if len(parts) != len(signatures) || len(parts) == 0 {
		return nil, nil, ErrCertificate
	}
	return blst.AggregateSignatures(parts).Marshal(), bitmap, nil
}

// Signers are the validators of the bitmap, as indexes into a list of size validators. The bitmap has to have the length
// of the list and no bit beyond it.
func Signers(size int, bitmap []byte) ([]int, error) {
	if len(bitmap) != (size+7)/8 {
		return nil, ErrCertificate
	}
	count := 0
	for _, b := range bitmap {
		count += bits.OnesCount8(b)
	}
	out := make([]int, 0, count)
	for i := 0; i < size; i++ {
		if bitmap[i/8]&(1<<(i%8)) != 0 {
			out = append(out, i)
		}
	}
	if len(out) != count {
		return nil, ErrCertificate
	}
	return out, nil
}

// VerifyAggregate checks a certificate of the message: at least quorum of the keys, whose order is the one of the bitmap.
// It gives the indexes of the signers.
func VerifyAggregate(keys []blst.PublicKey, message, aggregate, bitmap []byte, quorum int) ([]int, error) {
	signers, err := Signers(len(keys), bitmap)
	if err != nil {
		return nil, err
	}
	if len(signers) < quorum || len(signers) == 0 {
		return nil, ErrCertificate
	}
	parts := make([]blst.PublicKey, len(signers))
	for i, s := range signers {
		parts[i] = keys[s]
	}
	public, err := blst.AggregatePublicKeys(parts)
	if err != nil {
		return nil, ErrCertificate
	}
	if err := Verify(public, message, aggregate); err != nil {
		return nil, err
	}
	return signers, nil
}

// Committee is what the validators of one height need for its certificates.
type Committee struct {
	Order  []common.Address // the validators in the order of the header before the block: the bits of a bitmap
	Keys   []blst.PublicKey // their keys
	Domain common.Hash      // the chain
	Secret blst.SecretKey   // the key of this node, nil when it is not the one registered for it
}

// Key is the key of the validator, nil when it is not one.
func (c *Committee) Key(validator common.Address) blst.PublicKey {
	for i, a := range c.Order {
		if a == validator && i < len(c.Keys) {
			return c.Keys[i]
		}
	}
	return nil
}

// Message is what is signed for data.
func (c *Committee) Message(data []byte) []byte { return Message(c.Domain, data) }
