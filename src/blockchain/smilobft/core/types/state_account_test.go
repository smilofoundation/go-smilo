package types

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/holiman/uint256"
)

// bigAccount and bigSlimAccount are the accounts as they were before the balance became a uint256 (go-ethereum
// #28598): a balance of either type must encode to the same bytes, or every state root would change.
type bigAccount struct {
	Nonce       uint64
	Balance     *big.Int
	SmiloPay    *big.Int
	BlockNumber *big.Int
	Root        common.Hash
	CodeHash    []byte
}

type bigSlimAccount struct {
	Nonce       uint64
	Balance     *big.Int
	SmiloPay    *big.Int
	BlockNumber *big.Int
	Root        []byte
	CodeHash    []byte
}

func TestStateAccountEncodingIsUnchanged(t *testing.T) {
	max256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	for _, balance := range []*big.Int{new(big.Int), big.NewInt(1), big.NewInt(127), big.NewInt(128), big.NewInt(1e18), max256} {
		smiloPay := new(big.Int).Mul(balance, big.NewInt(3))
		old := bigAccount{Nonce: 5, Balance: balance, SmiloPay: smiloPay, BlockNumber: big.NewInt(77), Root: common.HexToHash("0x01"), CodeHash: EmptyCodeHash.Bytes()}
		want, err := rlp.EncodeToBytes(&old)
		if err != nil {
			t.Fatal(err)
		}
		acct := StateAccount{Nonce: 5, Balance: uint256.MustFromBig(balance), SmiloPay: smiloPay, BlockNumber: big.NewInt(77), Root: common.HexToHash("0x01"), CodeHash: EmptyCodeHash.Bytes()}
		have, err := rlp.EncodeToBytes(&acct)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(have, want) {
			t.Fatalf("balance %v: account encoding changed:\nhave %x\nwant %x", balance, have, want)
		}
		var dec StateAccount
		if err := rlp.DecodeBytes(want, &dec); err != nil {
			t.Fatalf("balance %v: decoding the old encoding: %v", balance, err)
		}
		if dec.Balance.ToBig().Cmp(balance) != 0 || dec.SmiloPay.Cmp(smiloPay) != 0 || dec.Nonce != 5 {
			t.Fatalf("balance %v: decoded account differs: %+v", balance, dec)
		}

		// the snapshot (slim) form
		oldSlim := bigSlimAccount{Nonce: 5, Balance: balance, SmiloPay: smiloPay, BlockNumber: big.NewInt(77)}
		wantSlim, err := rlp.EncodeToBytes(&oldSlim)
		if err != nil {
			t.Fatal(err)
		}
		haveSlim := SlimAccountRLP(StateAccount{Nonce: 5, Balance: uint256.MustFromBig(balance), SmiloPay: smiloPay, BlockNumber: big.NewInt(77), Root: EmptyRootHash, CodeHash: EmptyCodeHash.Bytes()})
		if !bytes.Equal(haveSlim, wantSlim) {
			t.Fatalf("balance %v: slim account encoding changed:\nhave %x\nwant %x", balance, haveSlim, wantSlim)
		}
		full, err := FullAccount(wantSlim)
		if err != nil {
			t.Fatal(err)
		}
		if full.Balance.ToBig().Cmp(balance) != 0 {
			t.Fatalf("balance %v: slim decoding gives %v", balance, full.Balance)
		}
	}
	// a nil balance encodes as the empty string, as a nil big.Int does
	nilBig, _ := rlp.EncodeToBytes(&bigAccount{SmiloPay: new(big.Int), BlockNumber: new(big.Int), CodeHash: []byte{}})
	nilU256, _ := rlp.EncodeToBytes(&StateAccount{SmiloPay: new(big.Int), BlockNumber: new(big.Int), CodeHash: []byte{}})
	if !bytes.Equal(nilBig, nilU256) {
		t.Fatalf("nil balance: have %x want %x", nilU256, nilBig)
	}
}
