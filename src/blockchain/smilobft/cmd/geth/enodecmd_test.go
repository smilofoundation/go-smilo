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

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	proofTestKey      = "a4b489752489e0f47e410b8e8cbb1ac1b56770d202ffd45b346ca8355c602c91"
	proofTestTreasury = "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f"
)

// The contract recovers the address of the node key from the proof, with the prefix of an
// Ethereum signed message over the 20 bytes of the treasury address.
func TestEnodeProofRecoversToTheNodeKey(t *testing.T) {
	key, err := crypto.HexToECDSA(proofTestKey)
	if err != nil {
		t.Fatal(err)
	}
	treasury := common.HexToAddress(proofTestTreasury)
	proof, err := enodeProof(key, treasury.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(treasury))
	hash := crypto.Keccak256([]byte(prefix), treasury.Bytes())
	pub, err := crypto.SigToPub(hash, proof)
	if err != nil {
		t.Fatal(err)
	}
	if crypto.PubkeyToAddress(*pub) != crypto.PubkeyToAddress(key.PublicKey) {
		t.Errorf("the proof recovers to %x, want the node key %x", crypto.PubkeyToAddress(*pub), crypto.PubkeyToAddress(key.PublicKey))
	}
}

func TestGenEnodeProof(t *testing.T) {
	tests := []struct {
		name, key, treasury, output string
		useFile                     bool
	}{
		{
			name:     "incorrect key in file",
			key:      proofTestKey + "@",
			treasury: proofTestTreasury,
			output:   "Fatal: Failed to load the private key: invalid character '@' at end of key file\n",
			useFile:  true,
		},
		{
			name:     "incorrect key hex",
			key:      proofTestKey + "@",
			treasury: proofTestTreasury,
			output:   "Fatal: Failed to parse the private key: invalid hex character '@' in private key\n",
		},
		{
			name:     "incorrect treasury format",
			key:      proofTestKey,
			treasury: proofTestTreasury[2:],
			output:   "Fatal: Failed to decode: hex string without 0x prefix\n",
			useFile:  true,
		},
		{
			// the proof Autonity's own command gives for this key and treasury
			name:     "success with a key file",
			key:      proofTestKey,
			treasury: proofTestTreasury,
			output:   "Signature hex: 0x2de76b1226530c7b1fc84e3cedfce6ade854ba8e3a65c0e214695fe814f4411c3c2c884053648d9ad8dfa57855d67f5911fd18687440314cd7916bc6619eaf5c01\n",
			useFile:  true,
		},
		{
			name:     "success with a key in hex",
			key:      proofTestKey,
			treasury: proofTestTreasury,
			output:   "Signature hex: 0x2de76b1226530c7b1fc84e3cedfce6ade854ba8e3a65c0e214695fe814f4411c3c2c884053648d9ad8dfa57855d67f5911fd18687440314cd7916bc6619eaf5c01\n",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var geth *testgeth
			if test.useFile {
				keyfile := filepath.Join(tmpdir(t), "key.prv")
				if err := ioutil.WriteFile(keyfile, []byte(test.key), 0600); err != nil {
					t.Fatal(err)
				}
				geth = runGeth(t, "genEnodeProof", "--nodekey", keyfile, test.treasury)
			} else {
				geth = runGeth(t, "genEnodeProof", "--nodekeyhex", test.key, test.treasury)
			}
			defer geth.ExpectExit()
			geth.Expect(test.output)
		})
	}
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
