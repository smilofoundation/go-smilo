// Package reproposaltest has what the tests of the engines share to check the limits of a proposal.
package reproposaltest

import (
	"math/big"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// LogGas is enough gas for LogTx with 100 times.
const LogGas = 150_000_000

// LogTx is a contract creation whose code logs 128 KiB as often as told: 100 times makes a receipt of 12.5 MiB.
func LogTx(nonce uint64, times byte, gasPrice *big.Int) *types.Transaction {
	// PUSH1 times, JUMPDEST, PUSH3 0x020000, PUSH1 0, LOG0, PUSH1 1, SWAP1, SUB, DUP1, PUSH1 2, JUMPI, STOP
	code := []byte{0x60, times, 0x5b, 0x62, 0x02, 0x00, 0x00, 0x60, 0x00, 0xa0, 0x60, 0x01, 0x90, 0x03, 0x80, 0x60, 0x02, 0x57, 0x00}
	return types.NewContractCreation(nonce, new(big.Int), LogGas, gasPrice, code)
}
