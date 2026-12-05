package acdefault

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/cmn/acdefault/generated"
)

func Deployer() common.Address {
	return common.HexToAddress("0x1336000000000000000000000000000000000000")
}

func Governance() common.Address {
	return common.HexToAddress("0x1336000000000000000000000000000000000000")
}

func Bytecode() string {
	return generated.Bytecode
}

func ABI() string {
	return generated.Abi
}
