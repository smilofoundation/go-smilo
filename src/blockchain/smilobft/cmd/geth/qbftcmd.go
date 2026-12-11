package main

import (
	"fmt"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/cmd/utils"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var qbftExtraDataCommand = &cli.Command{
	Action:    qbftExtraData,
	Name:      "qbftextradata",
	Usage:     "Print the extraData of the genesis block of a QBFT chain",
	ArgsUsage: "<validator address> [<validator address>...]",
	Description: `
The qbftextradata command prints the "extraData" field for the genesis file of a QBFT chain ("qbft" in the
config of the genesis): the validators, sorted, behind 32 bytes of vanity. Give it the addresses of the
validators of the first block.
`,
}

func qbftExtraData(ctx *cli.Context) error {
	if ctx.NArg() == 0 {
		utils.Fatalf("no validator address")
	}
	extra, err := qbftGenesisExtra(ctx.Args().Slice())
	if err != nil {
		utils.Fatalf("%v", err)
	}
	fmt.Println(hexutil.Encode(extra))
	return nil
}

// qbftGenesisExtra is the extra data of a QBFT genesis block: the validators, once each and sorted, as the engine
// keeps them in the header of every block.
func qbftGenesisExtra(addresses []string) ([]byte, error) {
	seen := make(map[common.Address]struct{}, len(addresses))
	validators := make([]common.Address, 0, len(addresses))
	for _, a := range addresses {
		if !common.IsHexAddress(a) {
			return nil, fmt.Errorf("%q is not an address", a)
		}
		addr := common.HexToAddress(a)
		if _, dup := seen[addr]; dup {
			return nil, fmt.Errorf("validator %v twice", addr)
		}
		seen[addr] = struct{}{}
		validators = append(validators, addr)
	}
	sort.Slice(validators, func(i, j int) bool { return validators[i].Cmp(validators[j]) < 0 })
	header := &types.Header{}
	if err := types.SetQBFTExtra(header, &types.QBFTExtra{Validators: validators, CommittedSeal: [][]byte{}}); err != nil {
		return nil, err
	}
	return header.Extra, nil
}
