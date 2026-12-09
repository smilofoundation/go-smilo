package types

import (
	"bytes"
	"encoding/json"
	"math/big"
	"reflect"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// withCancunFields gives a header the fields of the Cancun fork, and the fields of the forks before it that the
// encoding of the optional fields needs (a field can only be left out if all the ones after it are).
func withCancunFields(header *Header) *Header {
	cpy := CopyHeader(header)
	if cpy.MixDigest == TendermintDigest {
		// a seal has the length of a signature, the decoding checks it
		cpy.ProposerSeal = bytes.Repeat([]byte{7}, crypto.SignatureLength)
	}
	if cpy.BaseFee == nil {
		cpy.BaseFee = big.NewInt(875000000)
	}
	if cpy.WithdrawalsHash == nil {
		withdrawals := EmptyWithdrawalsHash
		cpy.WithdrawalsHash = &withdrawals
	}
	blobGasUsed, excessBlobGas := uint64(3*131072), uint64(786432)
	root := common.HexToHash("0xbeac04")
	cpy.BlobGasUsed = &blobGasUsed
	cpy.ExcessBlobGas = &excessBlobGas
	cpy.ParentBeaconRoot = &root
	return cpy
}

// A header with the fields of the Cancun fork has them after the ones of the forks before in its RLP encoding, in
// its JSON, in its copies and in what its hash covers.
func TestHeaderWithCancunFieldsRoundTrip(t *testing.T) {
	headers := goldenHeaders()
	var names []string
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := withCancunFields(headers[name])

		encoded, err := rlp.EncodeToBytes(header)
		if err != nil {
			t.Fatalf("%s: encoding: %v", name, err)
		}
		var decoded Header
		if err := rlp.DecodeBytes(encoded, &decoded); err != nil {
			t.Fatalf("%s: decoding: %v", name, err)
		}
		if decoded.BlobGasUsed == nil || *decoded.BlobGasUsed != *header.BlobGasUsed ||
			decoded.ExcessBlobGas == nil || *decoded.ExcessBlobGas != *header.ExcessBlobGas ||
			decoded.ParentBeaconRoot == nil || *decoded.ParentBeaconRoot != *header.ParentBeaconRoot {
			t.Errorf("%s: the fields of the Cancun fork did not survive the RLP round trip: %+v", name, decoded)
		}
		if decoded.Hash() != header.Hash() {
			t.Errorf("%s: the hash changed in the RLP round trip: have %x, want %x", name, decoded.Hash(), header.Hash())
		}
		// the fields are in the hash: without them the header is another header
		without := CopyHeader(header)
		without.BlobGasUsed, without.ExcessBlobGas, without.ParentBeaconRoot = nil, nil, nil
		if without.Hash() == header.Hash() {
			t.Errorf("%s: the hash does not cover the fields of the Cancun fork", name)
		}
		for field, change := range map[string]func(*Header){
			"blobGasUsed":      func(h *Header) { v := *h.BlobGasUsed + 1; h.BlobGasUsed = &v },
			"excessBlobGas":    func(h *Header) { v := *h.ExcessBlobGas + 1; h.ExcessBlobGas = &v },
			"parentBeaconRoot": func(h *Header) { v := common.Hash{0x99}; h.ParentBeaconRoot = &v },
		} {
			changed := CopyHeader(header)
			change(changed)
			if changed.Hash() == header.Hash() {
				t.Errorf("%s: the hash does not cover %s", name, field)
			}
			if changed.MixDigest == TendermintDigest || changed.MixDigest == BFTDigest {
				if SigHash(changed) == SigHash(header) {
					t.Errorf("%s: what the proposer signs does not cover %s", name, field)
				}
			}
		}
		// copies keep them
		cpy := CopyHeader(header)
		if !reflect.DeepEqual(cpy.BlobGasUsed, header.BlobGasUsed) || !reflect.DeepEqual(cpy.ExcessBlobGas, header.ExcessBlobGas) ||
			!reflect.DeepEqual(cpy.ParentBeaconRoot, header.ParentBeaconRoot) {
			t.Errorf("%s: CopyHeader lost a field of the Cancun fork", name)
		}
		if cpy.BlobGasUsed == header.BlobGasUsed || cpy.ParentBeaconRoot == header.ParentBeaconRoot {
			t.Errorf("%s: CopyHeader shares the pointers of the fields of the Cancun fork", name)
		}
		// JSON
		data, err := json.Marshal(header)
		if err != nil {
			t.Fatalf("%s: JSON: %v", name, err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot"} {
			if _, ok := fields[key]; !ok {
				t.Errorf("%s: the JSON of the header has no %s: %s", name, key, data)
			}
		}
		var fromJSON Header
		if err := json.Unmarshal(data, &fromJSON); err != nil {
			t.Fatalf("%s: unmarshal: %v", name, err)
		}
		if fromJSON.Hash() != header.Hash() {
			t.Errorf("%s: the hash changed in the JSON round trip: have %x, want %x", name, fromJSON.Hash(), header.Hash())
		}
	}
}

// The block gives the fields of its header which are pointers as copies.
func TestBlockCancunFieldAccessors(t *testing.T) {
	header := withCancunFields(goldenHeaders()["london"])
	block := NewBlockWithHeader(header)
	if block.BlobGasUsed() == nil || *block.BlobGasUsed() != *header.BlobGasUsed {
		t.Errorf("BlobGasUsed: have %v, want %v", block.BlobGasUsed(), *header.BlobGasUsed)
	}
	if block.ExcessBlobGas() == nil || *block.ExcessBlobGas() != *header.ExcessBlobGas {
		t.Errorf("ExcessBlobGas: have %v, want %v", block.ExcessBlobGas(), *header.ExcessBlobGas)
	}
	if block.BeaconRoot() == nil || *block.BeaconRoot() != *header.ParentBeaconRoot {
		t.Errorf("BeaconRoot: have %v, want %v", block.BeaconRoot(), *header.ParentBeaconRoot)
	}
	*block.BlobGasUsed() = 1
	if *block.BlobGasUsed() != *header.BlobGasUsed {
		t.Errorf("the accessor shares the field of the header")
	}
}
