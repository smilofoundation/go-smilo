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

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"gopkg.in/urfave/cli.v1"

	"go-smilo/src/blockchain/smilobft/cmd/utils"
)

// The Autonity contract registers a validator with a proof that the owner of the node key and the owner of
// the oracle key chose its treasury account: both keys sign the treasury address (the contract of 0.10.1 asked
// for the node key only, the one of 0.12.0 for both). These two commands are how an operator makes the key and
// the proof.
var (
	writeAddressFlag = cli.BoolFlag{
		Name:  "writeaddress",
		Usage: "writes out the node's public key on stdout",
	}

	ownershipProofCommand = cli.Command{
		Action: utils.MigrateFlags(genOwnershipProof),
		Name:   "genOwnershipProof",
		Usage:  "Generate the proof of ownership of the node key and the oracle key",
		Flags: []cli.Flag{
			utils.NodeKeyFileFlag,
			utils.NodeKeyHexFlag,
			utils.OracleKeyFileFlag,
			utils.OracleKeyHexFlag,
		},
		Description: `
    	geth genOwnershipProof
		Generates a proof, given a node private key, an oracle private key and the
		treasury address. The proof is printed on stdout as a hex string. Pass it as
		it is when registering the validator (registerValidator).
		There are two ways to pass the node key
			1. --nodekey <node key file name>
			2. --nodekeyhex <node key in hex>
		Similarly there are two ways to pass the oracle key
			1. --oraclekey <oracle key file name>
			2. --oraclekeyhex <oracle key in hex>`,
		ArgsUsage: "<treasury>",
		Category:  "MISCELLANEOUS COMMANDS",
	}

	genNodeKeyCommand = cli.Command{
		Action: utils.MigrateFlags(genNodeKey),
		Name:   "genNodeKey",
		Usage:  "Generate node key",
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
)

// signTreasury signs the treasury address with a key. The message carries the prefix of an
// Ethereum signed message, as the contract recovers it (web3.eth.sign is compatible).
func signTreasury(key *ecdsa.PrivateKey, treasury []byte) ([]byte, error) {
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(treasury))
	hash := crypto.Keccak256Hash([]byte(prefix), treasury)
	return crypto.Sign(hash.Bytes(), key)
}

// ownershipProof is the proof of ownership of the node key and the oracle key for a treasury address: the
// signature of the node key, then the signature of the oracle key (65 bytes each), which is what the Autonity
// contract takes as the multisig.
func ownershipProof(nodeKey, oracleKey *ecdsa.PrivateKey, treasury []byte) ([]byte, error) {
	nodeSignature, err := signTreasury(nodeKey, treasury)
	if err != nil {
		return nil, err
	}
	oracleSignature, err := signTreasury(oracleKey, treasury)
	if err != nil {
		return nil, err
	}
	return append(nodeSignature, oracleSignature...), nil
}

// loadKey reads a key from a file or from its hex form, whichever flag is set.
func loadKey(ctx *cli.Context, fileFlag, hexFlag cli.StringFlag, what string) *ecdsa.PrivateKey {
	if fileName := ctx.GlobalString(fileFlag.Name); fileName != "" {
		key, err := crypto.LoadECDSA(fileName)
		if err != nil {
			utils.Fatalf("Failed to load the %s private key: %v", what, err)
		}
		return key
	}
	if keyHex := ctx.GlobalString(hexFlag.Name); keyHex != "" {
		key, err := crypto.HexToECDSA(keyHex)
		if err != nil {
			utils.Fatalf("Failed to parse the %s private key: %v", what, err)
		}
		return key
	}
	utils.Fatalf("The %s key is not provided: use --%s or --%s. Usage: geth genOwnershipProof [options] <treasuryAddress>", what, fileFlag.Name, hexFlag.Name)
	return nil
}

// genOwnershipProof prints the proof of ownership of a node key and an oracle key for a treasury address.
func genOwnershipProof(ctx *cli.Context) error {
	args := ctx.Args()
	if len(args) != 1 {
		utils.Fatalf(`Usage: geth genOwnershipProof [options] <treasuryAddress>`)
	}
	nodeKey := loadKey(ctx, utils.NodeKeyFileFlag, utils.NodeKeyHexFlag, "node")
	oracleKey := loadKey(ctx, utils.OracleKeyFileFlag, utils.OracleKeyHexFlag, "oracle")

	data, err := hexutil.Decode(args[0])
	if err != nil {
		utils.Fatalf("Failed to decode: %v", err)
	}
	proof, err := ownershipProof(nodeKey, oracleKey, data)
	if err != nil {
		utils.Fatalf("Failed to sign: %v", err)
	}
	fmt.Println("Signature hex:", hexutil.Encode(proof))
	return nil
}

// genNodeKey writes a new node key to a file.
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
