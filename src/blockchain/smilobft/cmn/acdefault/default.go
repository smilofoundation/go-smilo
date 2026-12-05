package acdefault

import (
	"encoding/hex"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/params/generated"
)

func Deployer() common.Address {
	return common.HexToAddress("0x1336000000000000000000000000000000000000")
}

func Governance() common.Address {
	return common.HexToAddress("0x1336000000000000000000000000000000000000")
}

// Bytecode is the bytecode of the Autonity contract of the release, in hex.
func Bytecode() string {
	return hex.EncodeToString(generated.AutonityBytecode)
}

// ABI is the ABI of the Autonity contract of the release, as JSON text.
func ABI() string {
	return generated.AutonityAbiJSON
}
