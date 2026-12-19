package blscert

import (
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

func keys(t *testing.T, n int) ([]common.Address, []blst.SecretKey, []blst.PublicKey) {
	t.Helper()
	addrs, secrets, publics := make([]common.Address, n), make([]blst.SecretKey, n), make([]blst.PublicKey, n)
	for i := range secrets {
		var err error
		if secrets[i], err = blst.RandKey(); err != nil {
			t.Fatal(err)
		}
		addrs[i], publics[i] = common.Address{byte(i + 1)}, secrets[i].PublicKey()
	}
	return addrs, secrets, publics
}

func TestCertificate(t *testing.T) {
	for _, n := range []int{1, 4, 8, 9, 17} {
		addrs, secrets, publics := keys(t, n)
		domain := Domain(big.NewInt(10), common.Hash{1})
		message := Message(domain, []byte("block"))
		quorum := (2*n + 2) / 3
		signatures := map[common.Address][]byte{}
		var want []int
		for i := n - quorum; i < n; i++ { // the last ones: the bits of the higher bytes
			signatures[addrs[i]] = secrets[i].Sign(message).Marshal()
			want = append(want, i)
		}
		aggregate, bitmap, err := Aggregate(addrs, signatures)
		if err != nil {
			t.Fatal(err)
		}
		got, err := VerifyAggregate(publics, message, aggregate, bitmap, quorum)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d validators: %v %v, want %v", n, got, err, want)
		}
		bad := func(what string, m, a, b []byte, q int) {
			t.Helper()
			if _, err := VerifyAggregate(publics, m, a, b, q); !errors.Is(err, ErrCertificate) {
				t.Fatalf("%d validators, %s: %v", n, what, err)
			}
		}
		bad("fewer than the quorum", message, aggregate, bitmap, quorum+1)
		bad("another message", Message(domain, []byte("other")), aggregate, bitmap, quorum)
		bad("another chain", Message(Domain(big.NewInt(11), common.Hash{1}), []byte("block")), aggregate, bitmap, quorum)
		bad("another genesis", Message(Domain(big.NewInt(10), common.Hash{2}), []byte("block")), aggregate, bitmap, quorum)
		bad("a short bitmap", message, aggregate, bitmap[:len(bitmap)-1], quorum)
		bad("a long bitmap", message, aggregate, append(append([]byte{}, bitmap...), 0), quorum)
		bad("no bitmap bit", message, aggregate, make([]byte, len(bitmap)), 0)
		bad("no signature", message, nil, bitmap, quorum)
		if n%8 != 0 {
			beyond := append([]byte{}, bitmap...)
			beyond[len(beyond)-1] |= 0x80
			bad("a bit beyond the validators", message, aggregate, beyond, quorum)
		}
		if quorum < n {
			more := append([]byte{}, bitmap...)
			more[0] |= 1
			bad("a signer which did not sign", message, aggregate, more, quorum)
		}
		// a signature twice in an aggregate is not two signers
		if n > 1 {
			part, _ := blst.SignatureFromBytes(secrets[0].Sign(message).Marshal())
			twice := blst.AggregateSignatures([]blst.Signature{part, part}).Marshal()
			bitmapOfTwo := make([]byte, (n+7)/8)
			bitmapOfTwo[0] = 3
			bad("one signature twice", message, twice, bitmapOfTwo, 1)
		}
	}
}

func TestAggregateOfAStranger(t *testing.T) {
	addrs, secrets, _ := keys(t, 2)
	message := Message(common.Hash{}, []byte("x"))
	for name, sigs := range map[string]map[common.Address][]byte{
		"a stranger":      {addrs[0]: secrets[0].Sign(message).Marshal(), {9}: secrets[1].Sign(message).Marshal()},
		"nothing":         {},
		"not a signature": {addrs[0]: []byte{1, 2, 3}},
	} {
		if _, _, err := Aggregate(addrs, sigs); err == nil {
			t.Errorf("%s was aggregated", name)
		}
	}
}

// A proof is of the key, the validator and the chain: it cannot be taken over.
func TestProofOfPossession(t *testing.T) {
	_, secrets, _ := keys(t, 2)
	chain, me := big.NewInt(10), common.Address{1}
	key, proof := Prove(chain, me, secrets[0])
	public, err := CheckKey(chain, me, key, proof)
	if err != nil || !reflect.DeepEqual(public.Marshal(), key) {
		t.Fatal(err)
	}
	other, _ := Prove(chain, me, secrets[1])
	signedAsVote := secrets[0].Sign(proofMessage(chain, me, key)).Marshal()
	for name, c := range map[string]struct {
		chain      *big.Int
		validator  common.Address
		key, proof []byte
	}{
		"another validator":     {chain, common.Address{2}, key, proof},
		"another chain":         {big.NewInt(11), me, key, proof},
		"another key":           {chain, me, other, proof},
		"no proof":              {chain, me, key, nil},
		"no key":                {chain, me, nil, proof},
		"an ordinary signature": {chain, me, key, signedAsVote},
		"the zero key":          {chain, me, make([]byte, 48), proof},
	} {
		if _, err := CheckKey(c.chain, c.validator, c.key, c.proof); !errors.Is(err, ErrProof) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
