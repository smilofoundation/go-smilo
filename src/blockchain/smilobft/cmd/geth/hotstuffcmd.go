package main

import (
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/cmd/utils"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/params"
)

var hotstuffChainIDFlag = &cli.Uint64Flag{Name: "chainid", Usage: "chain id of the HotStuff chain"}

var hotstuffBLSKeyCommand = &cli.Command{
	Action:    hotstuffBLSKey,
	Name:      "hotstuffblskey",
	Usage:     "Print the \"bls-keys\" entry of a HotStuff validator",
	ArgsUsage: "<autonitykeys file>",
	Flags:     []cli.Flag{hotstuffChainIDFlag},
	Description: `
The hotstuffblskey command prints the BLS public key of a validator and the proof that it holds it, for the
"bls-keys" of the "jolteon", "chainedhotstuff" or "fasthotstuff" section of the genesis config, for the "hotstuff" section
(chains with "bls-block") and for hotstuff.propose.
Give it the keys file of the validator (<datadir>/geth/autonitykeys, "geth genAutonityKeys" makes one) and the
chain id.
`,
}

func hotstuffBLSKey(ctx *cli.Context) error {
	if ctx.NArg() != 1 || ctx.Uint64(hotstuffChainIDFlag.Name) == 0 {
		utils.Fatalf("usage: geth hotstuffblskey --chainid <id> <autonitykeys file>")
	}
	out, err := hotstuffBLSKeyEntry(ctx.Args().First(), new(big.Int).SetUint64(ctx.Uint64(hotstuffChainIDFlag.Name)))
	if err != nil {
		utils.Fatalf("%v", err)
	}
	fmt.Println(string(out))
	return nil
}

// hotstuffBLSKeyEntry is {"<address>": {"key": ..., "proof": ...}} of the keys file.
func hotstuffBLSKeyEntry(file string, chainID *big.Int) ([]byte, error) {
	nodeKey, blsKey, err := autcrypto.LoadAutonityKeys(file)
	if err != nil {
		return nil, fmt.Errorf("could not read the keys file: %w", err)
	}
	address := crypto.PubkeyToAddress(nodeKey.PublicKey)
	key, proof := blscert.Prove(chainID, address, blsKey)
	return json.Marshal(map[common.Address]params.BLSKey{address: {Key: key, Proof: proof}})
}
