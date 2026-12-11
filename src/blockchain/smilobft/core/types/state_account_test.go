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

// On a chain without SmiloPay (params.ChainConfig.NoSmiloPay) the accounts are Ethereum's four fields: the bytes are
// the ones go-ethereum has, in the full and in the slim form, and they decode back (the SmiloPay of such an account
// is 0 at block 0).
func TestPlainAccountEncodingIsEthereums(t *testing.T) {
	type ethAccount struct {
		Nonce    uint64
		Balance  *uint256.Int
		Root     common.Hash
		CodeHash []byte
	}
	type ethSlimAccount struct {
		Nonce    uint64
		Balance  *uint256.Int
		Root     []byte
		CodeHash []byte
	}
	defer SetPlainAccounts(SetPlainAccounts(true))

	account := StateAccount{Nonce: 5, Balance: uint256.NewInt(1e18), SmiloPay: big.NewInt(99), BlockNumber: big.NewInt(77), Root: common.HexToHash("0x01"), CodeHash: EmptyCodeHash.Bytes()}
	want, err := rlp.EncodeToBytes(&ethAccount{Nonce: 5, Balance: uint256.NewInt(1e18), Root: common.HexToHash("0x01"), CodeHash: EmptyCodeHash.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	have, err := rlp.EncodeToBytes(&account)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, want) {
		t.Fatalf("full account: have %x, want %x", have, want)
	}
	if byValue, _ := rlp.EncodeToBytes(account); !bytes.Equal(byValue, want) {
		t.Fatalf("full account by value: have %x, want %x", byValue, want)
	}
	var back StateAccount
	if err := rlp.DecodeBytes(have, &back); err != nil {
		t.Fatal(err)
	}
	if back.Nonce != 5 || back.Balance.Cmp(account.Balance) != 0 || back.Root != account.Root || back.SmiloPay.Sign() != 0 || back.BlockNumber.Sign() != 0 {
		t.Fatalf("decoded: %+v", back)
	}

	// the slim form (snapshots and snap sync) has the empty root and code hash left out
	slim := SlimAccountRLP(StateAccount{Nonce: 1, Balance: uint256.NewInt(7), SmiloPay: big.NewInt(3), BlockNumber: big.NewInt(4), Root: EmptyRootHash, CodeHash: EmptyCodeHash.Bytes()})
	wantSlim, _ := rlp.EncodeToBytes(&ethSlimAccount{Nonce: 1, Balance: uint256.NewInt(7)})
	if !bytes.Equal(slim, wantSlim) {
		t.Fatalf("slim account: have %x, want %x", slim, wantSlim)
	}
	full, err := FullAccount(slim)
	if err != nil {
		t.Fatal(err)
	}
	if full.Nonce != 1 || full.Balance.Cmp(uint256.NewInt(7)) != 0 || full.Root != EmptyRootHash {
		t.Fatalf("full account of the slim one: %+v", full)
	}
	fullRLP, err := FullAccountRLP(slim)
	if err != nil {
		t.Fatal(err)
	}
	wantFull, _ := rlp.EncodeToBytes(&ethAccount{Nonce: 1, Balance: uint256.NewInt(7), Root: EmptyRootHash, CodeHash: EmptyCodeHash.Bytes()})
	if !bytes.Equal(fullRLP, wantFull) {
		t.Fatalf("full rlp of the slim account: have %x, want %x", fullRLP, wantFull)
	}
}

// The setting is off by default and the accounts have the six fields of go-smilo, by value and by pointer.
func TestAccountEncodingDefaultIsSmilo(t *testing.T) {
	if PlainAccounts() {
		t.Fatal("the encoding of the accounts of go-smilo is the default")
	}
	account := StateAccount{Nonce: 5, Balance: uint256.NewInt(1), SmiloPay: big.NewInt(2), BlockNumber: big.NewInt(3), Root: EmptyRootHash, CodeHash: EmptyCodeHash.Bytes()}
	byPointer, err := rlp.EncodeToBytes(&account)
	if err != nil {
		t.Fatal(err)
	}
	byValue, err := rlp.EncodeToBytes(account)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(byPointer, byValue) {
		t.Fatalf("by pointer %x, by value %x", byPointer, byValue)
	}
	var fields []rlp.RawValue
	if err := rlp.DecodeBytes(byPointer, &fields); err != nil || len(fields) != 6 {
		t.Fatalf("an account has %d fields (%v), want 6", len(fields), err)
	}
}
