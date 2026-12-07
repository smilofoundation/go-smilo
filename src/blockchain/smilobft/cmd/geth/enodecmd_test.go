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
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

func TestGenPOP(t *testing.T) {

	tests := []struct {
		name, nodeKey, oracleKey, treasury, output      string
		useNodeKeyFile, useOracleKeyFile, legacyNodeKey bool
	}{
		{
			name:             "use correct legacy node key file to generate POP",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a579",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			useNodeKeyFile:   true,
			useOracleKeyFile: true,
			legacyNodeKey:    true,
		},
		{
			name:             "incorrect node key file",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3@",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "Fatal: Failed to load the node private key: invalid character '@' at end of key file\n",
			useNodeKeyFile:   true,
			useOracleKeyFile: true,
		},
		{
			name:             "incorrect node key hex",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3@",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "Fatal: Failed to parse the node private key: invalid hex character '@' in node key\n",
			useNodeKeyFile:   false,
			useOracleKeyFile: false,
		},
		{
			name:             "incorrect oracle key file",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301@",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "Fatal: Failed to load the oracle private key: invalid character '@' at end of key file\n",
			useNodeKeyFile:   false,
			useOracleKeyFile: true,
		},
		{
			name:             "incorrect oracle key hex",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301@",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "Fatal: Failed to parse the oracle private key: invalid hex character '@' in private key\n",
			useNodeKeyFile:   false,
			useOracleKeyFile: false,
		},
		{
			name:             "incorrect treasury format",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "Fatal: Failed to decode: hex string without 0x prefix\n",
			useNodeKeyFile:   true,
			useOracleKeyFile: true,
		},
		{
			name:             "success with key files",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "0xbb20d3fc5401cdf47ef59db8b581552a02023f10abd9bed4386ccdceb8522e7646bb72efcd669b98301fb040f2772c5553da50e0ee541aa84a5e67ff35e5c22c0123dce5d268ac692308a5f046c5a605da3ac66aff78810615eff008318b2e16001fe8d4e8735180cc46fe80e84a4580d80b82d51161676342cd54c6854faa823200ad9523bebfdde66ee5b881c2d5b02a8beddca3ef541f77af7e3e407f1e8d7bbf35b0bd12d9706f0872fac905ec4e0a1b0e1c99759de48f0d84cfca3e69d7535ada2c6b5ac3ae673e1de2d9acfbfb9623608ee3ba0a55d7f357322a9c3cad94f1\n",
			useNodeKeyFile:   true,
			useOracleKeyFile: true,
		},
		{
			name:             "success with key hex",
			nodeKey:          "f1ab65d8d07ab6a7a2ab8419fa5bbaf8938f45556387d43f3f15967bc599a5793cca398a63081b656790184794b9997073620e5d862750fd61b6e7fec3399ce3",
			oracleKey:        "198227888008a50b57bfb4d70ef5c4a3ef085538b148842fe3628b9005d66301",
			treasury:         "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f",
			output:           "0xbb20d3fc5401cdf47ef59db8b581552a02023f10abd9bed4386ccdceb8522e7646bb72efcd669b98301fb040f2772c5553da50e0ee541aa84a5e67ff35e5c22c0123dce5d268ac692308a5f046c5a605da3ac66aff78810615eff008318b2e16001fe8d4e8735180cc46fe80e84a4580d80b82d51161676342cd54c6854faa823200ad9523bebfdde66ee5b881c2d5b02a8beddca3ef541f77af7e3e407f1e8d7bbf35b0bd12d9706f0872fac905ec4e0a1b0e1c99759de48f0d84cfca3e69d7535ada2c6b5ac3ae673e1de2d9acfbfb9623608ee3ba0a55d7f357322a9c3cad94f1\n",
			useNodeKeyFile:   false,
			useOracleKeyFile: false,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			genPOPWithExpect(t, test.nodeKey, test.oracleKey, test.treasury, test.output, test.useNodeKeyFile, test.useOracleKeyFile, test.legacyNodeKey)
		})
	}
}

func genPOPWithExpect(t *testing.T, nodeKey, oracleKey, treasury, expected string, useNodeKeyFile, useOracleKeyFile, legacyNodeKey bool) {
	dir := tmpdir(t)
	var geth *testgeth
	if useNodeKeyFile && useOracleKeyFile {
		nodeKeyFile := filepath.Join(dir, "nodekey.prv")
		if err := ioutil.WriteFile(nodeKeyFile, []byte(nodeKey), 0600); err != nil {
			t.Error(err)
		}
		oracleKeyFile := filepath.Join(dir, "oraclekey.prv")
		if err := ioutil.WriteFile(oracleKeyFile, []byte(oracleKey), 0600); err != nil {
			t.Error(err)
		}
		geth = runGeth(t, "genOwnershipProof", "--autonitykeys", nodeKeyFile, "--oraclekey", oracleKeyFile, treasury)
	} else if !useNodeKeyFile && !useOracleKeyFile {
		geth = runGeth(t, "genOwnershipProof", "--autonitykeyshex", nodeKey, "--oraclekeyhex", oracleKey, treasury)
	} else if !useNodeKeyFile && useOracleKeyFile {
		oracleKeyFile := filepath.Join(dir, "oraclekey.prv")
		if err := ioutil.WriteFile(oracleKeyFile, []byte(oracleKey), 0600); err != nil {
			t.Error(err)
		}
		geth = runGeth(t, "genOwnershipProof", "--autonitykeyshex", nodeKey, "--oraclekey", oracleKeyFile, treasury)
	} else if useNodeKeyFile && !useOracleKeyFile {
		nodeKeyfile := filepath.Join(dir, "nodekey.prv")
		if err := ioutil.WriteFile(nodeKeyfile, []byte(nodeKey), 0600); err != nil {
			t.Error(err)
		}
		geth = runGeth(t, "genOwnershipProof", "--autonitykeys", nodeKeyfile, "--oraclekeyhex", oracleKey, treasury)
	}
	defer geth.ExpectExit()
	if !legacyNodeKey {
		geth.Expect(expected)
		return
	}

	// wait for the child process to flush the new generated key to FS.
	time.Sleep(time.Second * 2)
	// construct expected string from generated consensus key.
	nKey, cKey, err := autcrypto.LoadAutonityKeys(filepath.Join(dir, "nodekey.prv"))
	require.NoError(t, err)
	oKey, err := crypto.LoadECDSA(filepath.Join(dir, "oraclekey.prv"))
	require.NoError(t, err)
	pop, err := autcrypto.AutonityPOPProof(nKey, oKey, treasury, cKey)
	require.NoError(t, err)
	expectedOutPut := fmt.Sprintf("%s\n", hexutil.Encode(pop))
	geth.Expect(expectedOutPut)
}

func TestGenAutonityKeys(t *testing.T) {
	tests := []struct {
		name, outKeyFile, output string
		writeAddr                bool
	}{
		{
			name:       "invalid key file",
			outKeyFile: "",
			writeAddr:  false,
		},
		{
			name:       "success",
			outKeyFile: "test.key",
			writeAddr:  false,
		},
		{
			name:       "success with write public address",
			outKeyFile: "test.key",
			writeAddr:  true,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			genAutonityKeysWithExpect(t, test.outKeyFile, test.writeAddr)
		})
	}
}

func genAutonityKeysWithExpect(t *testing.T, fileName string, writeAddr bool) {
	dir := tmpdir(t)
	var geth *testgeth
	var expected string
	keyfile := filepath.Join(dir, fileName)
	if writeAddr {
		geth = runGeth(t, "genAutonityKeys", "--writeaddress", keyfile)
	} else {
		geth = runGeth(t, "genAutonityKeys", keyfile)
	}

	output := string(geth.Output())
	if len(fileName) != 0 {
		privateKey, consensusKey, err := autcrypto.LoadAutonityKeys(keyfile)
		if err != nil {
			t.Errorf("Failed to load the private key: %v", err)
			return
		}
		if writeAddr {
			expected = fmt.Sprintf("Node address: %s\nNode public key: 0x%x\nConsensus public key: %v\n",
				crypto.PubkeyToAddress(privateKey.PublicKey).String(),
				crypto.FromECDSAPub(&privateKey.PublicKey)[1:], consensusKey.PublicKey().Hex())
		}
	} else {
		expected = "Fatal: could not save the keys: open " + keyfile + ": is a directory\n"
	}

	if output != expected {
		t.Error("output dosen't match, Actual: ", output, "\nExpected: ", expected)
	}

	defer geth.ExpectExit()
}

// The command of the earlier releases still makes a node key file, which the node reads.
func TestGenNodeKey(t *testing.T) {
	for _, writeAddr := range []bool{false, true} {
		writeAddr := writeAddr
		t.Run(fmt.Sprintf("writeaddress=%v", writeAddr), func(t *testing.T) {
			t.Parallel()
			keyfile := filepath.Join(tmpdir(t), "test.key")
			args := []string{"genNodeKey"}
			if writeAddr {
				args = append(args, "--writeaddress") // urfave/cli v2 reads no flag after the first argument
			}
			args = append(args, keyfile)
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

// --nodekey and --nodekeyhex of the earlier releases still give the identity of the node, on the chains which have
// no consensus key (Sport, SportDAO, Istanbul, and the developer chain).
func TestNodeKeyFlagsOfTheEarlierReleases(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	id := enode.PubkeyToIDV4(&key.PublicKey).String()
	file := filepath.Join(tmpdir(t), "nodekey")
	require.NoError(t, crypto.SaveECDSA(file, key))

	for name, flags := range map[string][]string{
		"file": {"--nodekey", file},
		"hex":  {"--nodekeyhex", fmt.Sprintf("%x", crypto.FromECDSA(key))},
	} {
		flags := flags
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--dev", "--lightkdf", "--datadir", tmpdir(t), "--maxpeers", "0", "--port", "0",
				"--nodiscover", "--nat", "none", "--ipcdisable"}, flags...)
			geth := runGeth(t, append(args, "--exec", "admin.nodeInfo.id", "console")...)
			defer geth.ExpectExit()
			geth.Expect(`"` + id + `"` + "\n")
		})
	}
}

// The node key of the earlier releases and the keys file are two ways to give the same thing: both together are
// refused.
func TestNodeKeyFlagAndKeysFileAreExclusive(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	file := filepath.Join(tmpdir(t), "nodekey")
	require.NoError(t, crypto.SaveECDSA(file, key))

	geth := runGeth(t, "--dev", "--datadir", tmpdir(t), "--nodekey", file, "--autonitykeys", file, "console")
	defer geth.ExpectExit()
	geth.ExpectRegexp(`Fatal: Options "nodekey" and "nodekeyhex" are mutually exclusive with "autonitykeys" and "autonitykeyshex"`)
}

// A proof without the oracle key is refused: the contract wants the signatures of both keys (and the proof of
// possession of the consensus key).
func TestGenOwnershipProofNeedsTheOracleKey(t *testing.T) {
	key, consensusKey, err := autcrypto.GenAutonityKeys()
	require.NoError(t, err)
	nodeKeys := fmt.Sprintf("%x%x", crypto.FromECDSA(key), consensusKey.Marshal())
	geth := runGeth(t, "genOwnershipProof", "--autonitykeyshex", nodeKeys, "0x850c1eb8d190e05845ad7f84ac95a318c8aab07f")
	defer geth.ExpectExit()
	geth.ExpectRegexp("Fatal: The oracle key is not provided.*\\n")
}
