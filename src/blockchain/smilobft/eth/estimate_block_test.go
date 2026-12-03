package eth

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// go-ethereum 1.9.22 lets eth_estimateGas take the block to estimate on, by number or by
// hash, and uses the pending block when there is none. An estimate on a block has to use
// the state of that block: the funded account is there from the genesis on.
func TestEstimateGasOnABlock(t *testing.T) {
	backend, chain, holder, _ := resultBackend(t)
	defer chain.Stop()

	to := common.HexToAddress("0xaa")
	args := ethapi.CallArgs{From: &holder, To: &to, Value: (*hexutil.Big)(big.NewInt(1))}
	api := ethapi.NewPublicBlockChainAPI(backend)
	estimate := func(ref rpc.BlockNumberOrHash) (hexutil.Uint64, error) {
		return api.EstimateGas(context.Background(), args, &ref)
	}

	for name, ref := range map[string]rpc.BlockNumberOrHash{
		"latest":      rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber),
		"genesis":     rpc.BlockNumberOrHashWithNumber(rpc.BlockNumber(0)),
		"block 2":     rpc.BlockNumberOrHashWithNumber(rpc.BlockNumber(2)),
		"hash of 3":   rpc.BlockNumberOrHashWithHash(chain.GetBlockByNumber(3).Hash(), false),
		"hash of tip": rpc.BlockNumberOrHashWithHash(chain.CurrentBlock().Hash(), true),
	} {
		gas, err := estimate(ref)
		require.NoError(t, err, name)
		assert.Equal(t, hexutil.Uint64(params.TxGas), gas, name)
	}

	// a block which is not there is an error, not a panic
	_, err := estimate(rpc.BlockNumberOrHashWithNumber(rpc.BlockNumber(500)))
	assert.Error(t, err)
}
