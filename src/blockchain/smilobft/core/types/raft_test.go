package types

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func raftHeader() *Header {
	return &Header{Number: big.NewInt(3), Difficulty: big.NewInt(1), MixDigest: RaftDigest, Extra: make([]byte, RaftExtraVanity+RaftExtraSeal)}
}

// The signature recovers the signer, whatever the vanity; a field changed afterwards, or an extra of another length, does not.
func TestRaftSealHashAndSigner(t *testing.T) {
	key, _ := crypto.GenerateKey()
	h := raftHeader()
	copy(h.Extra, "a vanity")
	hash, err := RaftSealHash(h)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := crypto.Sign(hash.Bytes(), key)
	copy(h.Extra[RaftExtraVanity:], sig)

	if got, err := RaftSealHash(h); err != nil || got != hash {
		t.Fatalf("the seal hash depends on the signature: %v %v", got, err)
	}
	if got, err := RaftSigner(h); err != nil || got != crypto.PubkeyToAddress(key.PublicKey) {
		t.Fatalf("signer %v %v", got, err)
	}
	// the block hash has the signature in it
	h2 := CopyHeader(h)
	h2.Extra[RaftExtraVanity] ^= 1
	if h.Hash() == h2.Hash() {
		t.Fatal("the hash of the block does not cover the signature")
	}
	// a changed field is another signer
	h3 := CopyHeader(h)
	h3.Time++
	if got, _ := RaftSigner(h3); got == crypto.PubkeyToAddress(key.PublicKey) {
		t.Fatal("a header changed after it was signed has the signer")
	}
	for _, n := range []int{0, RaftExtraVanity, RaftExtraVanity + RaftExtraSeal - 1, RaftExtraVanity + RaftExtraSeal + 1} {
		bad := raftHeader()
		bad.Extra = make([]byte, n)
		if _, err := RaftSealHash(bad); err != ErrInvalidRaftExtra {
			t.Errorf("extra of %d bytes: %v", n, err)
		}
		if _, err := RaftSigner(bad); err == nil {
			t.Errorf("extra of %d bytes has a signer", n)
		}
	}
}

// The signature of a block has one form: the other form of it can be made by anyone, and it is another hash of the same block.
func TestRaftSignatureIsCanonical(t *testing.T) {
	key, _ := crypto.GenerateKey()
	h := raftHeader()
	hash, _ := RaftSealHash(h)
	sig, _ := crypto.Sign(hash.Bytes(), key)
	copy(h.Extra[RaftExtraVanity:], sig)
	want := crypto.PubkeyToAddress(key.PublicKey)
	if got, err := RaftSigner(h); err != nil || got != want {
		t.Fatalf("the signature of the key: %v %v", got, err)
	}

	// s -> N - s with the other recovery id: the same signer to the plain recovery, another signature
	n := crypto.S256().Params().N
	s := new(big.Int).SetBytes(sig[32:64])
	high := make([]byte, 65)
	copy(high, sig[:32])
	copy(high[32:64], new(big.Int).Sub(n, s).FillBytes(make([]byte, 32)))
	high[64] = sig[64] ^ 1
	if pub, err := crypto.SigToPub(hash.Bytes(), high); err != nil || crypto.PubkeyToAddress(*pub) != want {
		t.Fatalf("the test needs the other form to recover the same signer: %v", err)
	}
	sibling := CopyHeader(h)
	copy(sibling.Extra[RaftExtraVanity:], high)
	if _, err := RaftSigner(sibling); !errors.Is(err, ErrInvalidRaftSignature) {
		t.Fatalf("the other form of the signature: %v", err)
	}
	// v as 27 and 28
	legacy := CopyHeader(h)
	legacy.Extra[RaftExtraVanity+64] += 27
	if _, err := RaftSigner(legacy); !errors.Is(err, ErrInvalidRaftSignature) {
		t.Fatalf("v of 27: %v", err)
	}
}
