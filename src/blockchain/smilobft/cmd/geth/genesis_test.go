// Copyright 2016 The go-ethereum Authors
// This file is part of go-ethereum.
//
// go-ethereum is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// go-ethereum is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with go-ethereum. If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

//1000000000000000000000000000 == 0x446c3b15f9926687d2c40534fdb564000000000000

// The nonces differ from the default genesis block's, so that a failed init
// cannot pass the tests.
var customGenesisTests = []struct {
	name    string
	genesis string
	query   string
	result  string
}{
	// Plain genesis file without anything extra
	{
		name: "Plain genesis file without anything extra",
		genesis: `{
			"alloc"      : {},
			"coinbase"   : "0x0000000000000000000000000000000000000000",
			"difficulty" : "0x20000",
			"extraData"  : "",
			"gasLimit"   : "0x2fefd8",
			"nonce"      : "0x0000000000001338",
			"mixhash"    : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"parentHash" : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"timestamp"  : "0x00",
			"config"     : {"isSmilo":false, "terminalTotalDifficulty":0}
		}`,
		query:  "eth.getBlock(0).nonce",
		result: "0x0000000000001338",
	},
	// Genesis file with an empty chain configuration (ensure missing fields work)
	{
		name: "Genesis file with an empty chain configuration (ensure missing fields work)",
		genesis: `{
			"alloc"      : {},
			"coinbase"   : "0x0000000000000000000000000000000000000000",
			"difficulty" : "0x20000",
			"extraData"  : "",
			"gasLimit"   : "0x2fefd8",
			"nonce"      : "0x0000000000001338",
			"mixhash"    : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"parentHash" : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"timestamp"  : "0x00",
			"config"     : {"isSmilo":false, "terminalTotalDifficulty":0}
		}`,
		query:  "eth.getBlock(0).nonce",
		result: "0x0000000000001338",
	},
	// Genesis file with specific chain configurations
	{
		name: "Genesis file with specific chain configurations",
		genesis: `{
			"alloc"      : {},
			"coinbase"   : "0x0000000000000000000000000000000000000000",
			"difficulty" : "0x20000",
			"extraData"  : "",
			"gasLimit"   : "0x2fefd8",
			"nonce"      : "0x0000000000001338",
			"mixhash"    : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"parentHash" : "0x0000000000000000000000000000000000000000000000000000000000000000",
			"timestamp"  : "0x00",
			"config"     : {
				"homesteadBlock" : 42,
				"daoForkBlock"   : 141,
				"daoForkSupport" : true,
				"isSmilo" : false,
				"terminalTotalDifficulty" : 0
			}
		}`,
		query:  "eth.getBlock(0).nonce",
		result: "0x0000000000001338",
	},
	{
		name: "Genesis file with --testnet configuration",
		genesis: `{
  "alloc": {
    "ecf7e57d01d3d155e5fc33dbc7a58355685ba39c": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "c0ce2fd65f71c6ce82d22db11fcf7ca43357f172": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "7cb791430d2461268691bfba6e35d8a8c7ea2e63": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "d54924701cd0d94d677d0a66dee75c978e175c74": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "2f65a895741143953aabed3680177594818a5f9a": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "497c8fe926bc88b61e736afe7aae2ea21414671f": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000"
    },
    "0fbc07ebdce2bfead66f1686d67f9ea5c759e433": {
      "balance": "0x446c3b15f9926687d2c40534fdb564000000000000" 
    }
  },
  "coinbase": "0x0000000000000000000000000000000000000000",
  "config": {
    "homesteadBlock": 0,
    "byzantiumBlock": 0,
    "eip150Block": 0,
    "eip150Hash": "0x0000000000000000000000000000000000000000000000000000000000000000",
    "eip155Block": 0,
    "eip158Block": 0,
    "petersburgBlock": 0,
    "constantinopleBlock": 0,
    "sport": {
      "epoch": 30000,
      "policy": 0
    },
    "isSmilo": true,
    "isGas": true,
    "isGasRefunded": true,
    "chainId": 10,
    "required_min_funds": 1
  },
  "extraData": "0x0000000000000000000000000000000000000000000000000000000000000000f8d9f89394ecf7e57d01d3d155e5fc33dbc7a58355685ba39c94c0ce2fd65f71c6ce82d22db11fcf7ca43357f172947cb791430d2461268691bfba6e35d8a8c7ea2e6394d54924701cd0d94d677d0a66dee75c978e175c74942f65a895741143953aabed3680177594818a5f9a94497c8fe926bc88b61e736afe7aae2ea21414671f940fbc07ebdce2bfead66f1686d67f9ea5c759e433b8410000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000c0",
  "gasLimit": "0xE0000000",
  "difficulty": "0x1",
  "mixHash": "0x63746963616c2062797a616e74696e65206661756c7420746f6c6572616e6365",
  "nonce": "0x0000000000001338",
  "parentHash": "0x0000000000000000000000000000000000000000000000000000000000000000",
  "timestamp": "0x00"
}`,
		query:  "eth.getBlock(0).nonce",
		result: "0x0000000000001338",
	},
}

// Tests that initializing Geth with a custom genesis block and chain definitions
// work properly.
func TestCustomGenesis(t *testing.T) {
	for i, tt := range customGenesisTests {

		t.Run(tt.name, func(t *testing.T) {
			// Create a temporary data directory to use and inspect later
			datadir := tmpdir(t)
			defer os.RemoveAll(datadir)

			// Initialize the data directory with the custom genesis block
			json := filepath.Join(datadir, "genesis.json")
			if err := ioutil.WriteFile(json, []byte(tt.genesis), 0600); err != nil {
				t.Fatalf("test %d: failed to write genesis file: %v", i, err)
			}
			init := runGeth(t, "--datadir", datadir, "init", json)
			init.WaitExit()
			if status := init.ExitStatus(); status != 0 {
				t.Fatalf("test %d: init failed with status %d:\n%s", i, status, init.StderrText())
			}

			// Query the custom genesis block
			geth := runGeth(t,
				"--datadir", datadir, "--maxpeers", "0", "--port", "0",
				"--nodiscover", "--nat", "none", "--ipcdisable",
				"--exec", tt.query, "console")
			geth.ExpectRegexp(tt.result)
			geth.ExpectExit()
		})
	}
}

// Tests that --genesis initialises a new node at start, that the node keeps its
// chain without the flag, and that another genesis block is refused.
func TestGenesisFlag(t *testing.T) {
	tt := customGenesisTests[0]

	datadir := tmpdir(t)
	defer os.RemoveAll(datadir)

	genesisFile := filepath.Join(datadir, "genesis.json")
	if err := ioutil.WriteFile(genesisFile, []byte(tt.genesis), 0600); err != nil {
		t.Fatalf("failed to write genesis file: %v", err)
	}
	other := strings.Replace(tt.genesis, tt.result, "0x0000000000001339", 1)
	otherFile := filepath.Join(datadir, "other.json")
	if err := ioutil.WriteFile(otherFile, []byte(other), 0600); err != nil {
		t.Fatalf("failed to write genesis file: %v", err)
	}

	console := func(extra ...string) *testgeth {
		args := append([]string{
			"--datadir", datadir, "--maxpeers", "0", "--port", "0",
			"--nodiscover", "--nat", "none", "--ipcdisable",
		}, extra...)
		return runGeth(t, append(args, "--exec", tt.query, "console")...)
	}

	for _, extra := range [][]string{{"--genesis", genesisFile}, nil, {"--genesis", genesisFile}} {
		geth := console(extra...)
		geth.ExpectRegexp(tt.result)
		geth.ExpectExit()
	}

	geth := console("--genesis", otherFile)
	geth.WaitExit()
	if !strings.Contains(geth.StderrText(), "failed to write genesis block") {
		t.Errorf("another genesis block was not refused, stderr:\n%s", geth.StderrText())
	}
}
