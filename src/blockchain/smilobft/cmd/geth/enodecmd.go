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

// The Autonity contract of 0.10.1 registers a validator with a proof that the owner of the
// node key chose its treasury account: the node key signs the treasury address. These two
// commands are how an operator makes the key and the proof.
var (
	writeAddressFlag = cli.BoolFlag{
		Name:  "writeaddress",
		Usage: "writes out the node's public key on stdout",
	}

	enodeProofCommand = cli.Command{
		Action: utils.MigrateFlags(genEnodeProof),
		Name:   "genEnodeProof",
		Usage:  "Generate enode proof",
		Flags: []cli.Flag{
			utils.NodeKeyFileFlag,
			utils.NodeKeyHexFlag,
		},
		Description: `
    	geth genEnodeProof
		Generate a proof given a private key and the treasury address.
		The proof is printed on stdout as a hex string. Pass it as it is
		when registering the validator.
		There are two ways to pass the node key
			1. --nodekey <node key file name>
			2. --nodekeyhex <node key in hex>`,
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

// enodeProof signs the treasury address with the node key. The message carries the prefix
// of an Ethereum signed message, as the contract recovers it (web3.eth.sign is compatible).
func enodeProof(key *ecdsa.PrivateKey, treasury []byte) ([]byte, error) {
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(treasury))
	hash := crypto.Keccak256Hash([]byte(prefix), treasury)
	return crypto.Sign(hash.Bytes(), key)
}

// genEnodeProof prints the proof of ownership of a node key for a treasury address.
func genEnodeProof(ctx *cli.Context) error {
	args := ctx.Args()
	if len(args) != 1 {
		utils.Fatalf(`Usage: geth genEnodeProof [options] <treasuryAddress>`)
	}

	var (
		privateKey *ecdsa.PrivateKey
		err        error
	)
	if fileName := ctx.GlobalString(utils.NodeKeyFileFlag.Name); fileName != "" {
		privateKey, err = crypto.LoadECDSA(fileName)
		if err != nil {
			utils.Fatalf("Failed to load the private key: %v", err)
		}
	} else if privateKeyHex := ctx.GlobalString(utils.NodeKeyHexFlag.Name); privateKeyHex != "" {
		privateKey, err = crypto.HexToECDSA(privateKeyHex)
		if err != nil {
			utils.Fatalf("Failed to parse the private key: %v", err)
		}
	} else {
		utils.Fatalf(`Usage: geth genEnodeProof [options] <treasuryAddress>`)
	}

	data, err := hexutil.Decode(args[0])
	if err != nil {
		utils.Fatalf("Failed to decode: %v", err)
	}
	signature, err := enodeProof(privateKey, data)
	if err != nil {
		utils.Fatalf("Failed to sign: %v", err)
	}
	fmt.Println("Signature hex:", hexutil.Encode(signature))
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
