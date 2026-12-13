// Copyright 2021 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package types

import (
	"bytes"
	"encoding/json"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// testCommitteeKeys are the consensus keys of the committee of the test headers: a member has a BLS key.
var testCommitteeKeys = func() []blst.SecretKey {
	var keys []blst.SecretKey
	for _, hex := range []string{
		"667e85b8b64622c4b8deadf59964e4c6ae38768a54dbbbc8bbd926777b896584",
		"1b1cc854a8b1e2d0c32a6dd83f5f1a5eb1fdb58f1e5cf5c6e0b7d0e1c9a8f7d6",
	} {
		key, err := blst.SecretKeyFromHex(hex)
		if err != nil {
			panic(err)
		}
		keys = append(keys, key)
	}
	return keys
}()

// testQuorumCertificate is a certificate of the first of the committee.
func testQuorumCertificate() *AggregateSignature {
	certificate := &AggregateSignature{}
	certificate.Signature = testCommitteeKeys[0].Sign([]byte("0xcafe")).(*blst.BlsSignature)
	certificate.Signers = NewSigners(2)
	certificate.Signers.increment(0, common.Big1)
	return certificate
}

// testEpoch is the epoch of the test headers: the committee of the epoch the block ends.
func testEpoch(committee *Committee) *Epoch {
	return &Epoch{
		PreviousEpochBlock: common.Big0,
		NextEpochBlock:     big.NewInt(30),
		Committee:          committee,
		OmissionDelta:      big.NewInt(5),
		Eip1559: &Eip1559Params{
			MinBaseFee:               big.NewInt(1000),
			BaseFeeChangeDenominator: big.NewInt(8),
			ElasticityMultiplier:     big.NewInt(2),
			GasLimitBoundDivisor:     big.NewInt(1024),
		},
	}
}

func tendermintTestHeader() *Header {
	// a voting power which does not fit in 64 bits: JSON numbers lose it in most clients
	power, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	return &Header{
		ParentHash: common.HexToHash("0x01"),
		UncleHash:  EmptyUncleHash,
		Root:       common.HexToHash("0x02"),
		TxHash:     EmptyRootHash,
		Difficulty: big.NewInt(1),
		Number:     big.NewInt(7),
		GasLimit:   30000000,
		Time:       1000,
		Extra:      []byte{},
		MixDigest:  TendermintDigest,
		Epoch: testEpoch(&Committee{Members: []CommitteeMember{
			{Address: common.HexToAddress("0xaa"), VotingPower: power, ConsensusKeyBytes: testCommitteeKeys[0].PublicKey().Marshal(), ConsensusKey: testCommitteeKeys[0].PublicKey()},
			{Address: common.HexToAddress("0xbb"), VotingPower: big.NewInt(5), ConsensusKeyBytes: testCommitteeKeys[1].PublicKey().Marshal(), ConsensusKey: testCommitteeKeys[1].PublicKey(), Index: 1},
		}}),
		ProposerSeal:       []byte{1, 2, 3},
		Round:              3,
		QuorumCertificate:  testQuorumCertificate(),
		ActivityProof:      testQuorumCertificate(),
		ActivityProofRound: 2,
	}
}

// A Tendermint header has to survive its own JSON: clients (ethclient, the console) get
// it from the RPC and read it with Header.UnmarshalJSON.
func TestTendermintHeaderJSONRoundTrip(t *testing.T) {
	header := tendermintTestHeader()
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}

	// the fields are fields of the header, not JSON hidden in extraData
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"epoch", "proposerSeal", "round", "quorumCertificate", "activityProof", "activityProofRound"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("the JSON of the header has no field %q: %s", name, data)
		}
	}
	if string(fields["extraData"]) != `"0x"` {
		t.Errorf("extraData of a Tendermint header: have %s, want \"0x\"", fields["extraData"])
	}
	if string(fields["round"]) != `"0x3"` {
		t.Errorf("round: have %s, want \"0x3\"", fields["round"])
	}

	var decoded Header
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Hash() != header.Hash() {
		t.Errorf("hash after the round trip: have %x, want %x", decoded.Hash(), header.Hash())
	}
	if decoded.Round != header.Round || !reflect.DeepEqual(decoded.ProposerSeal, header.ProposerSeal) {
		t.Errorf("round and proposer seal: have %d %x, want %d %x", decoded.Round, decoded.ProposerSeal, header.Round, header.ProposerSeal)
	}
	have, _ := rlp.EncodeToBytes(decoded.QuorumCertificate)
	want, _ := rlp.EncodeToBytes(header.QuorumCertificate)
	if !bytes.Equal(have, want) {
		t.Errorf("quorum certificate: have %x, want %x", have, want)
	}
	if decoded.ActivityProofRound != header.ActivityProofRound {
		t.Errorf("activity proof round: have %d, want %d", decoded.ActivityProofRound, header.ActivityProofRound)
	}
	have, _ = rlp.EncodeToBytes(decoded.ActivityProof)
	want, _ = rlp.EncodeToBytes(header.ActivityProof)
	if !bytes.Equal(have, want) {
		t.Errorf("activity proof: have %x, want %x", have, want)
	}
	if !decoded.Epoch.Equal(header.Epoch) {
		t.Fatalf("epoch: have %v, want %v", decoded.Epoch, header.Epoch)
	}
	if decoded.Epoch.Committee.Len() != header.Epoch.Committee.Len() {
		t.Fatalf("committee: have %d members, want %d", decoded.Epoch.Committee.Len(), header.Epoch.Committee.Len())
	}
	for i, member := range header.Epoch.Committee.Members {
		got := decoded.Epoch.Committee.Members[i]
		if got.Address != member.Address || got.VotingPower.Cmp(member.VotingPower) != 0 || !bytes.Equal(got.ConsensusKeyBytes, member.ConsensusKeyBytes) ||
			!bytes.Equal(got.ConsensusKey.Marshal(), member.ConsensusKey.Marshal()) || got.Index != member.Index {
			t.Errorf("committee member %d: have %v %v, want %v %v", i, got.Address, got.VotingPower, member.Address, member.VotingPower)
		}
	}
}

// The voting power is a hex quantity in JSON: a number does not keep more than 53 bits in
// most clients.
func TestCommitteeVotingPowerIsAHexQuantity(t *testing.T) {
	data, err := json.Marshal(tendermintTestHeader())
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Epoch struct {
			Committee struct {
				Members []struct {
					Address     common.Address `json:"address"`
					VotingPower string         `json:"votingPower"`
				} `json:"members"`
			} `json:"committee"`
		} `json:"epoch"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("the voting power is not a string: %v\n%s", err, data)
	}
	if members := fields.Epoch.Committee.Members; len(members) != 2 || members[1].VotingPower != "0x5" {
		t.Errorf("committee in JSON: %+v", members)
	}
}

// A header with no quorum certificate yet (a block which is not sealed), no proposer seal, no epoch and no activity
// proof (most blocks) has none of them in its JSON and gets the same hash back.
func TestTendermintHeaderJSONWithoutSeals(t *testing.T) {
	header := tendermintTestHeader()
	header.QuorumCertificate = nil
	header.ProposerSeal = nil
	header.Epoch = nil
	header.ActivityProof = nil
	header.ActivityProofRound = 0
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Header
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if decoded.Hash() != header.Hash() {
		t.Errorf("hash after the round trip: have %x, want %x", decoded.Hash(), header.Hash())
	}
}

// Headers of the other engines are the headers of Ethereum, with no field of ours.
func TestOtherHeadersHaveNoBFTFieldsInJSON(t *testing.T) {
	header := &Header{
		ParentHash: common.HexToHash("0x01"),
		UncleHash:  EmptyUncleHash,
		TxHash:     EmptyRootHash,
		Difficulty: big.NewInt(1),
		Number:     big.NewInt(7),
		Extra:      []byte{1, 2},
	}
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"epoch", "proposerSeal", "round", "quorumCertificate", "committedSeals", "activityProof", "activityProofRound", "reveal"} {
		if _, ok := fields[name]; ok {
			t.Errorf("a header of another engine has the field %q: %s", name, data)
		}
	}
	var decoded Header
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Hash() != header.Hash() || string(decoded.Extra) != string(header.Extra) {
		t.Errorf("round trip: have %x %x, want %x %x", decoded.Hash(), decoded.Extra, header.Hash(), header.Extra)
	}
}

// CopyHeader copies the fields one by one: a field added to Header and forgotten there is lost
// in every copy. Every exported field of the header below is set, so a new one fails here.
func TestCopyHeaderKeepsEveryField(t *testing.T) {
	header := tendermintTestHeader()
	header.Coinbase = common.HexToAddress("0xcc")
	header.ReceiptHash = common.HexToHash("0x03")
	header.Bloom = BytesToBloom([]byte{1})
	header.GasUsed = 21000
	header.Nonce = EncodeNonce(9)
	header.BaseFee = big.NewInt(7)
	withdrawalsHash := common.Hash{0x11}
	header.WithdrawalsHash = &withdrawalsHash
	blobGasUsed, excessBlobGas, beaconRoot := uint64(131072), uint64(262144), common.Hash{0x22}
	header.BlobGasUsed = &blobGasUsed
	header.ExcessBlobGas = &excessBlobGas
	header.ParentBeaconRoot = &beaconRoot
	requestsHash := common.Hash{0x33}
	header.RequestsHash = &requestsHash
	header.Extra = []byte{9}
	header.Reveal = &Reveal{Index: 3, Sig: []byte{1}}

	original := reflect.ValueOf(*header)
	cpy := reflect.ValueOf(*CopyHeader(header))
	for i := 0; i < original.NumField(); i++ {
		name := original.Type().Field(i).Name
		if !original.Type().Field(i).IsExported() {
			continue
		}
		if original.Field(i).IsZero() {
			t.Errorf("field %s is not set in this test: set it", name)
			continue
		}
		if !reflect.DeepEqual(original.Field(i).Interface(), cpy.Field(i).Interface()) {
			t.Errorf("field %s is not copied: have %v, want %v", name, cpy.Field(i).Interface(), original.Field(i).Interface())
		}
	}
}

// A node of an earlier release sends the fields of Tendermint for every header, round as a
// number. A client of this release reads the header of such a node: the fields count only for
// a Tendermint header (a spec client of the regression suite could not start a node otherwise).
func TestHeaderJSONOfAnEarlierReleaseWithOtherEngine(t *testing.T) {
	data := []byte(`{"parentHash":"0x0000000000000000000000000000000000000000000000000000000000000001",
		"sha3Uncles":"0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347",
		"miner":"0x0000000000000000000000000000000000000000",
		"stateRoot":"0x0000000000000000000000000000000000000000000000000000000000000000",
		"transactionsRoot":"0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421",
		"receiptsRoot":"0x0000000000000000000000000000000000000000000000000000000000000000",
		"logsBloom":"0x` + strings.Repeat("00", 256) + `",
		"difficulty":"0x1","number":"0x7","gasLimit":"0x0","gasUsed":"0x0","timestamp":"0x0",
		"extraData":"0x0102",
		"mixHash":"0x63746963616c2062797a616e74696e65206661756c7420746f6c6572616e6365",
		"nonce":"0x0000000000000000",
		"committee":null,"committedSeals":null,"round":0,"proposerSeal":null,"size":"0x1ff"}`)
	var header Header
	if err := json.Unmarshal(data, &header); err != nil {
		t.Fatalf("the header of an earlier release is not read: %v", err)
	}
	if header.Number.Uint64() != 7 || string(header.Extra) != "\x01\x02" || header.Round != 0 {
		t.Errorf("header: number %v, extra %x, round %d", header.Number, header.Extra, header.Round)
	}
}

// The consensus key of a committee member (Autonity 0.13.0) is in the JSON of the epoch of the header, as hex, and
// comes back decoded, with the index of the member in the committee.
func TestCommitteeConsensusKeyInJSON(t *testing.T) {
	header := tendermintTestHeader()
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Epoch struct {
			Committee struct {
				Members []struct {
					ConsensusKey string `json:"consensusKey"`
				} `json:"members"`
			} `json:"committee"`
		} `json:"epoch"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for i, member := range header.Epoch.Committee.Members {
		if want := hexutil.Encode(member.ConsensusKeyBytes); fields.Epoch.Committee.Members[i].ConsensusKey != want {
			t.Errorf("key %d in JSON: have %s, want %s", i, fields.Epoch.Committee.Members[i].ConsensusKey, want)
		}
	}

	var decoded Header
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	for i := range header.Epoch.Committee.Members {
		member := decoded.Epoch.Committee.Members[i]
		if member.ConsensusKey == nil || member.Index != uint64(i) {
			t.Errorf("member %d after decoding: key %v, index %d", i, member.ConsensusKey, member.Index)
		}
	}
}

// A header of a committee member whose key is not a BLS key is refused: the engine reads the keys of the committee.
func TestCommitteeWithAnInvalidConsensusKeyIsRefused(t *testing.T) {
	header := tendermintTestHeader()
	header.Epoch.Committee.Members[0].ConsensusKeyBytes = []byte{0xaa, 0xbb, 0xcc}
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Header
	if err := json.Unmarshal(data, &decoded); err == nil {
		t.Fatal("a header with an invalid consensus key was decoded")
	}
}
