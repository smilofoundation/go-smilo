package types

import (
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
