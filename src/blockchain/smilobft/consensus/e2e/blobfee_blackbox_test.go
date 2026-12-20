//go:build linux
// +build linux

package e2e

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
	"go-smilo/src/blockchain/smilobft/ethclient"
)

// On an Istanbul and a SportDAO network of the Cancun fork a blob transaction, sent with its blob over RPC, is mined,
// every node takes the block, and the Autonity contract shares the fee of the blob with the validators as it shares the
// fee of the gas (#289): it keeps only what the division among them leaves.
func TestAutonityBFTBlobFees(t *testing.T) {
	for _, engine := range autonityBFTEngines {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nodes := startAutonityBFT(t, engine, func(config map[string]interface{}) {
				config["berlinBlock"] = 0
				config["londonBlock"] = 0
				config["shanghaiTime"] = 0
				config["cancunTime"] = 0
				config["blobSchedule"] = map[string]interface{}{
					"cancun": map[string]int{"target": 3, "max": 6, "baseFeeUpdateFraction": 3338477},
				}
			})
			client := ethclient.NewClient(nodes[0].client)
			ctx := context.Background()
			nonce, err := client.NonceAt(ctx, nodes[0].address, nil)
			require.NoError(t, err)

			blob := new(kzg4844.Blob)
			commitment, err := kzg4844.BlobToCommitment(blob)
			require.NoError(t, err)
			proof, err := kzg4844.ComputeBlobProof(blob, commitment)
			require.NoError(t, err)
			sidecar := &types.BlobTxSidecar{Blobs: []kzg4844.Blob{*blob}, Commitments: []kzg4844.Commitment{commitment}, Proofs: []kzg4844.Proof{proof}}
			tx, err := types.SignTx(types.NewTx(&types.BlobTx{
				ChainID:    uint256.NewInt(uint64(chainID)),
				Nonce:      nonce,
				GasTipCap:  uint256.NewInt(1_000_000_000),
				GasFeeCap:  uint256.NewInt(100_000_000_000),
				Gas:        21000,
				To:         common.HexToAddress("0x00000000000000000000000000000000000000cc"),
				Value:      uint256.NewInt(42),
				BlobFeeCap: uint256.NewInt(1_000_000_000),
				BlobHashes: sidecar.BlobHashes(),
				Sidecar:    sidecar,
			}), types.LatestSignerForChainID(big.NewInt(int64(chainID))), nodes[0].key)
			require.NoError(t, err)
			require.NoError(t, client.SendTransaction(ctx, tx, bind.PrivateTxArgs{}))

			var receipt *types.Receipt
			eventually(t, 2*time.Minute, "the blob transaction is mined", func() (err error) {
				receipt, err = client.TransactionReceipt(ctx, tx.Hash())
				return err
			})
			require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
			require.Equal(t, uint64(131072), receipt.BlobGasUsed)
			require.True(t, receipt.BlobGasPrice.Sign() > 0)
			waitForBlockAfter(t, nodes, uint64(len(nodes)))
			checkSameBlocks(t, nodes)

			block, err := client.BlockByNumber(ctx, receipt.BlockNumber)
			require.NoError(t, err)
			require.Len(t, block.Transactions(), 1, "the sum below is of one transaction")
			fees := new(big.Int).Mul(receipt.EffectiveGasPrice, new(big.Int).SetUint64(receipt.GasUsed))
			fees.Add(fees, new(big.Int).Mul(receipt.BlobGasPrice, new(big.Int).SetUint64(receipt.BlobGasUsed)))

			// every validator has the same stake: each gets an equal part, rounded down, and the contract keeps the rest
			contract := crypto.CreateAddress(autonityBFTDeployer, 0)
			before, err := client.BalanceAt(ctx, contract, new(big.Int).Sub(receipt.BlockNumber, common.Big1))
			require.NoError(t, err)
			after, err := client.BalanceAt(ctx, contract, receipt.BlockNumber)
			require.NoError(t, err)
			rest := new(big.Int).Mod(fees, big.NewInt(int64(len(nodes))))
			require.Equal(t, rest.String(), new(big.Int).Sub(after, before).String(), "what the contract kept of the %v of fees", fees)
		})
	}
}
