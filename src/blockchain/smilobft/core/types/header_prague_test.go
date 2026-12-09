package types

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The values were computed with the header before it had the field of the Prague fork (RequestsHash, v1.14.13.0),
// for the headers of every form with the fields of the Cancun fork: a header without a requests hash keeps its
// encoding and its hash.
var goldenCancunHeaderFingerprints = map[string]string{
	"istanbul":            "istanbul rlp=0x49242d9193711dd17fecd42c7a1614688fd4911a19ce99fdb2ecdb9c0ccbc8e1 hash=0xcb650d68f6515140911a4dab286cea88d311f46ac89ef2fbccd01fd59aa81a42 sig=0x6bb9cb891c61dcc3ae0e9b71f93ba30865ebab0b7147fc608222851f727efe5c",
	"legacy":              "legacy rlp=0xe9a308f3d6942e985808357aca922ea59c6a4df3bb1b77cb3951d4ea0768d8b3 hash=0xe9a308f3d6942e985808357aca922ea59c6a4df3bb1b77cb3951d4ea0768d8b3",
	"london":              "london rlp=0xe9a308f3d6942e985808357aca922ea59c6a4df3bb1b77cb3951d4ea0768d8b3 hash=0xe9a308f3d6942e985808357aca922ea59c6a4df3bb1b77cb3951d4ea0768d8b3",
	"shanghai":            "shanghai rlp=0xc110f6377981dcd9b6ba253c8d9352939c092ac0bac20d71e018547f0b21981e hash=0xc110f6377981dcd9b6ba253c8d9352939c092ac0bac20d71e018547f0b21981e",
	"sport":               "sport rlp=0x82cbfab8f9044d0275f95762cd985ca7b44f4219483f2afe762e52043d713a53 hash=0x00c66182897bd63ecee40a09a37d95f32d116482c235f6b1c2ecc2210bed1608",
	"tendermint":          "tendermint rlp=0x2a74c388459888d960f4a99bd7d18872fd78812dfb1173f6a212d70c87fc5b6d hash=0x16f7c1291ccc1b089e02c7bd1836c78e50d970ef8d655665e60396ace7b014f0 sig=0x7ee35eb7755a9a887b50c56667bc4f976a85515cc0f9312d79abe1b385b78f06",
	"tendermint-shanghai": "tendermint-shanghai rlp=0x76004d8e26c0bffa2e0b8b754a1b144592e7bb4b8eae3f73c97d1681aa8b6720 hash=0x0acb839bd05da09b23a39c62b5604a9651e89fc4d1a63c7ed12a26a67b1e3e66 sig=0xb498a0cb51111f31be2f48fb0c1117c407adac577f86bdbd0894b0286e6e601a",
}

// A header of the Cancun fork, which has no requests hash, has the encoding and the hash it had before Prague.
func TestHeaderWithoutPragueFieldKeepsEncodingAndHash(t *testing.T) {
	headers := goldenHeaders()
	var names []string
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		have := goldenHeaderFingerprint(name, withCancunFields(headers[name]))
		if want := goldenCancunHeaderFingerprints[name]; have != want {
			t.Errorf("header %s changed:\nhave %s\nwant %s", name, have, want)
		}
	}
}

// The requests hash is the last field of the header: it follows the ones of the Cancun fork in the RLP encoding
// and in the JSON, it is in the copies, in the hash and in what the proposer signs.
func TestHeaderWithRequestsHashRoundTrip(t *testing.T) {
	headers := goldenHeaders()
	var names []string
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cancun := withCancunFields(headers[name])
		header := CopyHeader(cancun)
		requests := EmptyRequestsHash
		header.RequestsHash = &requests

		encoded, err := rlp.EncodeToBytes(header)
		if err != nil {
			t.Fatalf("%s: encoding: %v", name, err)
		}
		var decoded Header
		if err := rlp.DecodeBytes(encoded, &decoded); err != nil {
			t.Fatalf("%s: decoding: %v", name, err)
		}
		if decoded.RequestsHash == nil || *decoded.RequestsHash != EmptyRequestsHash {
			t.Errorf("%s: the requests hash did not survive the RLP round trip: %+v", name, decoded)
		}
		if decoded.ParentBeaconRoot == nil || *decoded.ParentBeaconRoot != *header.ParentBeaconRoot {
			t.Errorf("%s: the field before the requests hash changed: %+v", name, decoded)
		}
		if decoded.Hash() != header.Hash() {
			t.Errorf("%s: the hash changed in the RLP round trip: have %x, want %x", name, decoded.Hash(), header.Hash())
		}
		// the field is in the hash: without it the header is the one of the Cancun fork
		if cancun.Hash() == header.Hash() {
			t.Errorf("%s: the hash does not cover the requests hash", name)
		}
		changed := CopyHeader(header)
		other := common.Hash{0x99}
		changed.RequestsHash = &other
		if changed.Hash() == header.Hash() {
			t.Errorf("%s: the hash does not cover the value of the requests hash", name)
		}
		if changed.MixDigest == TendermintDigest || changed.MixDigest == BFTDigest {
			if SigHash(changed) == SigHash(header) {
				t.Errorf("%s: what the proposer signs does not cover the requests hash", name)
			}
		}
		// copies keep it, and do not share the pointer
		cpy := CopyHeader(header)
		if !reflect.DeepEqual(cpy.RequestsHash, header.RequestsHash) || cpy.RequestsHash == header.RequestsHash {
			t.Errorf("%s: CopyHeader does not copy the requests hash", name)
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
		if _, ok := fields["requestsHash"]; !ok {
			t.Errorf("%s: the JSON of the header has no requestsHash: %s", name, data)
		}
		var fromJSON Header
		if err := json.Unmarshal(data, &fromJSON); err != nil {
			t.Fatalf("%s: unmarshal: %v", name, err)
		}
		if fromJSON.Hash() != header.Hash() {
			t.Errorf("%s: the hash changed in the JSON round trip: have %x, want %x", name, fromJSON.Hash(), header.Hash())
		}
		// the JSON of a header of the Cancun fork has no value for requestsHash (null, as the other fields it has not)
		data, _ = json.Marshal(cancun)
		fields = nil
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if v, ok := fields["requestsHash"]; ok && string(v) != "null" {
			t.Errorf("%s: the JSON of a header before Prague has a requestsHash: %s", name, v)
		}
		// the block gives a copy
		block := NewBlockWithHeader(header)
		if got := block.RequestsHash(); got == nil || *got != EmptyRequestsHash {
			t.Errorf("%s: block.RequestsHash: have %v", name, got)
		}
	}
}

// The requests hash of no requests is the one of the empty hash, and a request of the type alone counts for nothing.
func TestCalcRequestsHash(t *testing.T) {
	if have := CalcRequestsHash(nil); have != EmptyRequestsHash {
		t.Errorf("no requests: have %x, want %x", have, EmptyRequestsHash)
	}
	if have := CalcRequestsHash([][]byte{{0x01}, {0x02}}); have != EmptyRequestsHash {
		t.Errorf("requests with no data: have %x, want %x", have, EmptyRequestsHash)
	}
	a := CalcRequestsHash([][]byte{{0x01, 0xaa}})
	b := CalcRequestsHash([][]byte{{0x01, 0xaa}, {0x02, 0xbb}})
	if a == EmptyRequestsHash || a == b {
		t.Errorf("a request is not in the hash: %x %x", a, b)
	}
}
