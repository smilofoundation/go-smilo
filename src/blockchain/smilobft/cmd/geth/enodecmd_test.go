// Copyright 2021 The go-smilo Authors
// This file is part of go-smilo.
//
// go-smilo is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// go-smilo is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with go-smilo. If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"fmt"
	"io/ioutil"
	"path/filepath"
	"testing"

	"crypto/ecdsa"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	proofTestNodeKey   = "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a579"
	proofTestOracleKey = "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301"
	proofTestTreasury  = "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f"
	// the proof Autonity's own command (0.12.0) gives for these keys and this treasury
	proofGolden = "0xbb20d3fc5401cdf47ef59db8b581552a02023f10abd9bed4386ccdceb8522e7646bb72efcd669b98301fb040f2772c5553da50e0ee541aa84a5e67ff35e5c22c0123dce5d268ac692308a5f046c5a605da3ac66aff78810615eff008318b2e16001fe8d4e8735180cc46fe80e84a4580d80b82d51161676342cd54c6854faa823200"
)

// The contract recovers the address of the node key and the one of the oracle key from the proof, with
// the prefix of an Ethereum signed message over the 20 bytes of the treasury address: the node key signs
// first, the oracle key second.
func TestOwnershipProofRecoversToBothKeys(t *testing.T) {
	nodeKey, err := crypto.HexToECDSA(proofTestNodeKey)
	if err != nil {
		t.Fatal(err)
	}
	oracleKey, err := crypto.HexToECDSA(proofTestOracleKey)
	if err != nil {
		t.Fatal(err)
	}
	treasury := common.HexToAddress(proofTestTreasury)
	proof, err := ownershipProof(nodeKey, oracleKey, treasury.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(proof) != 130 {
		t.Fatalf("the proof has %d bytes, the contract wants 130", len(proof))
	}
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(treasury))
	hash := crypto.Keccak256([]byte(prefix), treasury.Bytes())
	for i, want := range []*ecdsa.PrivateKey{nodeKey, oracleKey} {
		pub, err := crypto.SigToPub(hash, proof[i*65:(i+1)*65])
		if err != nil {
			t.Fatal(err)
		}
		if crypto.PubkeyToAddress(*pub) != crypto.PubkeyToAddress(want.PublicKey) {
			t.Errorf("signature %d recovers to %x, want %x", i, crypto.PubkeyToAddress(*pub), crypto.PubkeyToAddress(want.PublicKey))
		}
	}
	if got := hexutil.Encode(proof); got != proofGolden {
		t.Errorf("proof: have %s, want the one of Autonity's command %s", got, proofGolden)
	}
}

func TestGenOwnershipProof(t *testing.T) {
	tests := []struct {
		name, nodeKey, oracleKey, treasury, output string
		useNodeKeyFile, useOracleKeyFile           bool
	}{
		{
			name: "incorrect node key file", nodeKey: proofTestNodeKey + "@", oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output:         "Fatal: Failed to load the node private key: invalid character '@' at end of key file\n",
			useNodeKeyFile: true, useOracleKeyFile: true,
		},
		{
			name: "incorrect node key hex", nodeKey: proofTestNodeKey + "@", oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output: "Fatal: Failed to parse the node private key: invalid hex character '@' in private key\n",
		},
		{
			name: "incorrect oracle key file", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey + "@", treasury: proofTestTreasury,
			output:           "Fatal: Failed to load the oracle private key: invalid character '@' at end of key file\n",
			useOracleKeyFile: true,
		},
		{
			name: "incorrect oracle key hex", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey + "@", treasury: proofTestTreasury,
			output: "Fatal: Failed to parse the oracle private key: invalid hex character '@' in private key\n",
		},
		{
			name: "incorrect treasury format", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey, treasury: proofTestTreasury[2:],
			output:         "Fatal: Failed to decode: hex string without 0x prefix\n",
			useNodeKeyFile: true, useOracleKeyFile: true,
		},
		{
			name: "success with key files", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output:         "Signature hex: " + proofGolden + "\n",
			useNodeKeyFile: true, useOracleKeyFile: true,
		},
		{
			name: "success with keys in hex", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output: "Signature hex: " + proofGolden + "\n",
		},
		{
			name: "success with a node key file and an oracle key in hex", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output:         "Signature hex: " + proofGolden + "\n",
			useNodeKeyFile: true,
		},
		{
			name: "success with a node key in hex and an oracle key file", nodeKey: proofTestNodeKey, oracleKey: proofTestOracleKey, treasury: proofTestTreasury,
			output:           "Signature hex: " + proofGolden + "\n",
			useOracleKeyFile: true,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := tmpdir(t)
			args := []string{"genOwnershipProof"}
			if test.useNodeKeyFile {
				file := filepath.Join(dir, "nodekey.prv")
				if err := ioutil.WriteFile(file, []byte(test.nodeKey), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--nodekey", file)
			} else {
				args = append(args, "--nodekeyhex", test.nodeKey)
			}
			if test.useOracleKeyFile {
				file := filepath.Join(dir, "oraclekey.prv")
				if err := ioutil.WriteFile(file, []byte(test.oracleKey), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--oraclekey", file)
			} else {
				args = append(args, "--oraclekeyhex", test.oracleKey)
			}
			geth := runGeth(t, append(args, test.treasury)...)
			defer geth.ExpectExit()
			geth.Expect(test.output)
		})
	}
}

// A proof without the oracle key is refused: the contract of 0.12.0 wants two signatures.
func TestGenOwnershipProofNeedsTheOracleKey(t *testing.T) {
	geth := runGeth(t, "genOwnershipProof", "--nodekeyhex", proofTestNodeKey, proofTestTreasury)
	defer geth.ExpectExit()
	geth.ExpectRegexp("Fatal: The oracle key is not provided.*\\n")
}

func TestGenNodeKey(t *testing.T) {
	for _, writeAddr := range []bool{false, true} {
		writeAddr := writeAddr
		t.Run(fmt.Sprintf("writeaddress=%v", writeAddr), func(t *testing.T) {
			t.Parallel()
			keyfile := filepath.Join(tmpdir(t), "test.key")
			args := []string{"genNodeKey", keyfile}
			if writeAddr {
				args = append(args, "--writeaddress")
			}
			geth := runGeth(t, args...)
			output := string(geth.Output())
			geth.ExpectExit()

			key, err := crypto.LoadECDSA(keyfile)
			if err != nil {
				t.Fatalf("the key file is not a key: %v", err)
			}
			want := ""
			if writeAddr {
				want = fmt.Sprintf("%x\n", crypto.FromECDSAPub(&key.PublicKey)[1:])
			}
			if output != want {
				t.Errorf("output: have %q, want %q", output, want)
			}
		})
	}
}

func TestGenNodeKeyWithoutAFile(t *testing.T) {
	geth := runGeth(t, "genNodeKey")
	defer geth.ExpectExit()
	geth.Expect("Fatal: Out key file must be provided!! Usage: geth genNodeKey <outkeyfile> [options]\n")
}
