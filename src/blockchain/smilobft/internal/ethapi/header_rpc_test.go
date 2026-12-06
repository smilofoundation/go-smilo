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

package ethapi

import (
	"bytes"
	"encoding/json"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// A client (ethclient, the console's tools) reads the header an RPC call returns with
// Header.UnmarshalJSON: it has to get the header which was sent, committee included.
func TestTendermintRPCHeaderIsReadBackByAClient(t *testing.T) {
	power, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	// the committee has consensus keys (BLS), and the header a quorum certificate of the first member
	key, err := blst.RandKey()
	if err != nil {
		t.Fatal(err)
	}
	certificate := types.AggregateSignature{Signature: key.Sign([]byte("0xcafe")).(*blst.BlsSignature), Signers: types.NewSigners(2)}
	certificate.Signers.Increment(&types.CommitteeMember{Index: 0, VotingPower: big.NewInt(1)})
	header := &types.Header{
		ParentHash: common.HexToHash("0x01"),
		UncleHash:  types.EmptyUncleHash,
		TxHash:     types.EmptyRootHash,
		Difficulty: big.NewInt(1),
		Number:     big.NewInt(7),
		GasLimit:   30000000,
		Extra:      []byte{},
		MixDigest:  types.TendermintDigest,
		Committee: types.Committee{
			{Address: common.HexToAddress("0xaa"), VotingPower: power, ConsensusKeyBytes: key.PublicKey().Marshal(), ConsensusKey: key.PublicKey()},
			{Address: common.HexToAddress("0xbb"), VotingPower: big.NewInt(5), ConsensusKeyBytes: key.PublicKey().Marshal(), ConsensusKey: key.PublicKey(), Index: 1},
		},
		ProposerSeal:      []byte{1, 2, 3},
		Round:             3,
		QuorumCertificate: certificate,
	}

	data, err := json.Marshal(RPCMarshalHeader(header))
	if err != nil {
		t.Fatal(err)
	}
	var got types.Header
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("a client cannot read the header: %v\n%s", err, data)
	}
	if got.Hash() != header.Hash() {
		t.Errorf("hash: have %x, want %x", got.Hash(), header.Hash())
	}
	have, _ := rlp.EncodeToBytes(got.QuorumCertificate)
	want, _ := rlp.EncodeToBytes(header.QuorumCertificate)
	if got.Round != 3 || !bytes.Equal(have, want) || !reflect.DeepEqual(got.ProposerSeal, header.ProposerSeal) {
		t.Errorf("seals and round: have %x %x %d", have, got.ProposerSeal, got.Round)
	}
	if len(got.Committee) != 2 || got.Committee[0].VotingPower.Cmp(power) != 0 || got.Committee[1].Address != header.Committee[1].Address {
		t.Errorf("committee: have %v", got.Committee)
	}
}

// The header of another engine has none of the fields of Tendermint.
func TestOtherRPCHeadersHaveNoTendermintFields(t *testing.T) {
	header := &types.Header{
		UncleHash:  types.EmptyUncleHash,
		TxHash:     types.EmptyRootHash,
		Difficulty: big.NewInt(1),
		Number:     big.NewInt(7),
		MixDigest:  types.SportDigest,
	}
	result := RPCMarshalHeader(header)
	for _, name := range []string{"committee", "committedSeals", "round", "proposerSeal"} {
		if _, ok := result[name]; ok {
			t.Errorf("header of another engine has %q", name)
		}
	}
}
