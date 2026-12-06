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
	"crypto/ecdsa"
	"fmt"
	"os"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"gopkg.in/urfave/cli.v1"

	"go-smilo/src/blockchain/smilobft/cmd/utils"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The Autonity contract registers a validator with a proof of ownership: the node key and the oracle key sign the
// treasury address, and the consensus key (BLS) signs it as a proof of possession (Autonity 0.13.0). These two
// commands are how an operator makes the keys file and the proof.
var (
	writeAddressFlag = cli.BoolFlag{
		Name:  "writeaddress",
		Usage: "writes out the node's public key on stdout",
	}

	ownershipProofCommand = cli.Command{
		Action: utils.MigrateFlags(genOwnershipProof),
		Name:   "genOwnershipProof",
		Usage:  "Generate the proof of ownership of the node key, the oracle key and the consensus key",
		Flags: []cli.Flag{
			utils.AutonityKeysFileFlag,
			utils.AutonityKeysHexFlag,
			utils.OracleKeyFileFlag,
			utils.OracleKeyHexFlag,
		},
		Description: `
    	geth genOwnershipProof
		Generates an ownership proof, given the keys file of the node (the node key and
		the consensus key), the oracle private key and the treasury address. The proof is
		printed on stdout as a hex string. Pass it as it is when registering the validator
		(registerValidator). If the keys file has no consensus key (the file of an earlier
		release, a node key only), a new consensus key is made and appended to the file.
		There are two ways to pass the keys of the node
			1. --autonitykeys <keys file name>
			2. --autonitykeyshex <keys in hex>
		Similarly there are two ways to pass the oracle key
			1. --oraclekey <oracle key file name>
			2. --oraclekeyhex <oracle key in hex>`,
		ArgsUsage: "<treasury>",
		Category:  "MISCELLANEOUS COMMANDS",
	}

	genNodeKeyCommand = cli.Command{
		Action: utils.MigrateFlags(genNodeKey),
		Name:   "genNodeKey",
		Usage:  "Generate node key (for the chains which have no consensus key: use genAutonityKeys for Tendermint)",
		Flags: []cli.Flag{
			writeAddressFlag,
		},
		Description: `
    	geth genNodeKey <outkeyfile>
		Generate a node key and write it to the given file.
		Write out the node's public key on stdout with --writeaddress`,
		ArgsUsage: "<outkeyfile>",
		Category:  "MISCELLANEOUS COMMANDS",
	}

	genAutonityKeysCommand = cli.Command{
		Action: utils.MigrateFlags(genAutonityKeys),
		Name:   "genAutonityKeys",
		Usage:  "Generate the keys file of a node",
		Flags: []cli.Flag{
			writeAddressFlag,
		},
		Description: `
    	geth genAutonityKeys <outkeyfile>
		Generate a node key and a consensus key and write them to the given file.
		Write out the address and the public keys with --writeaddress`,
		ArgsUsage: "<outkeyfile>",
		Category:  "MISCELLANEOUS COMMANDS",
	}
)

// genOwnershipProof generates the ownership proof of the node key, the oracle key and the consensus key of a
// validator. If the keys file is of the format of the earlier releases (a node key only), it generates a random
// consensus key and appends it to the file.
func genOwnershipProof(ctx *cli.Context) error {
	args := ctx.Args()
	if len(args) != 1 {
		utils.Fatalf(`Usage: geth genOwnershipProof [options] <treasuryAddress>`)
	}

	var nodePrivateKey, oraclePrivateKey *ecdsa.PrivateKey
	var consensusKey blst.SecretKey
	var err error
	if nodeKeyFile := ctx.GlobalString(utils.AutonityKeysFileFlag.Name); nodeKeyFile != "" {
		s, statErr := os.Stat(nodeKeyFile)
		if statErr != nil {
			utils.Fatalf("Failed to load the node private key: %v", statErr)
		}
		if s.Size() < autcrypto.AutonityKeysLenInChar {
			// the file of an earlier release: the node key only
			nodePrivateKey, err = crypto.LoadECDSA(nodeKeyFile)
			if err != nil {
				utils.Fatalf("Failed to load the node private key: %v", err)
			}
			consensusKey, err = blst.RandKey()
			if err != nil {
				utils.Fatalf("Failed to generate node consensus key: %v", err)
			}
			if err = autcrypto.SaveAutonityKeys(nodeKeyFile, nodePrivateKey, consensusKey); err != nil {
				utils.Fatalf("Failed to save the node consensus key: %v", err)
			}
		} else {
			nodePrivateKey, consensusKey, err = autcrypto.LoadAutonityKeys(nodeKeyFile)
			if err != nil {
				utils.Fatalf("Failed to load the node private key: %v", err)
			}
		}
	} else if privateKeysHex := ctx.GlobalString(utils.AutonityKeysHexFlag.Name); privateKeysHex != "" {
		// the consensus key must be in the hex string
		nodePrivateKey, consensusKey, err = autcrypto.HexToAutonityKeys(privateKeysHex)
		if err != nil {
			utils.Fatalf("Failed to parse the node private key: %v", err)
		}
	} else {
		utils.Fatalf(`The keys of the node are not provided: use --%s or --%s. Usage: geth genOwnershipProof [options] <treasuryAddress>`,
			utils.AutonityKeysFileFlag.Name, utils.AutonityKeysHexFlag.Name)
	}

	if oracleKeyFile := ctx.GlobalString(utils.OracleKeyFileFlag.Name); oracleKeyFile != "" {
		oraclePrivateKey, err = crypto.LoadECDSA(oracleKeyFile)
		if err != nil {
			utils.Fatalf("Failed to load the oracle private key: %v", err)
		}
	} else if oracleKeyHex := ctx.GlobalString(utils.OracleKeyHexFlag.Name); oracleKeyHex != "" {
		oraclePrivateKey, err = crypto.HexToECDSA(oracleKeyHex)
		if err != nil {
			utils.Fatalf("Failed to parse the oracle private key: %v", err)
		}
	} else {
		utils.Fatalf(`The oracle key is not provided: use --%s or --%s. Usage: geth genOwnershipProof [options] <treasuryAddress>`,
			utils.OracleKeyFileFlag.Name, utils.OracleKeyHexFlag.Name)
	}

	signatures, err := autcrypto.AutonityPOPProof(nodePrivateKey, oraclePrivateKey, args[0], consensusKey)
	if err != nil {
		if err == hexutil.ErrMissingPrefix {
			utils.Fatalf("Failed to decode: hex string without 0x prefix")
		}
		utils.Fatalf("Failed to generate the Autonity proof of ownership: %v", err)
	}
	fmt.Println(hexutil.Encode(signatures))
	return nil
}

// genNodeKey writes a new node key to a file. A node of a Tendermint chain needs a consensus key too (see
// genAutonityKeys); the other engines have no use for one.
func genNodeKey(ctx *cli.Context) error {
	outKeyFile := ctx.Args().First()
	if len(outKeyFile) == 0 {
		utils.Fatalf("Out key file must be provided!! Usage: geth genNodeKey <outkeyfile> [options]")
	}
	nodeKey, err := crypto.GenerateKey()
	if err != nil {
		utils.Fatalf("could not generate key: %v", err)
	}
	if err = crypto.SaveECDSA(outKeyFile, nodeKey); err != nil {
		utils.Fatalf("could not save key %v", err)
	}
	if ctx.Bool(writeAddressFlag.Name) {
		fmt.Printf("%x\n", crypto.FromECDSAPub(&nodeKey.PublicKey)[1:])
	}
	return nil
}

// genAutonityKeys generates a node key and a consensus key, and writes them to a file.
func genAutonityKeys(ctx *cli.Context) error {
	outKeyFile := ctx.Args().First()
	if len(outKeyFile) == 0 {
		utils.Fatalf("Out key file must be provided!! Usage: geth genAutonityKeys <outkeyfile> [options]")
	}

	nodeKey, consensusKey, err := autcrypto.GenAutonityKeys()
	if err != nil {
		utils.Fatalf("could not generate the keys: %v", err)
	}
	if err = autcrypto.SaveAutonityKeys(outKeyFile, nodeKey, consensusKey); err != nil {
		utils.Fatalf("could not save the keys: %v", err)
	}
	if ctx.Bool(writeAddressFlag.Name) {
		fmt.Printf("Node address: %s\n", crypto.PubkeyToAddress(nodeKey.PublicKey).String())
		fmt.Printf("Node public key: 0x%x\n", crypto.FromECDSAPub(&nodeKey.PublicKey)[1:])
		fmt.Println("Consensus public key:", consensusKey.PublicKey().Hex())
	}
	return nil
}
