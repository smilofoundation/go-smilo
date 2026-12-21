package miner

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/private"
)

// downVault is a blackbox which cannot be reached.
type downVault struct{ stubVault }

func (downVault) Get(hash []byte) ([]byte, error) {
	return nil, &private.UnreachableError{Hash: hash, Err: errors.New("down")}
}

// A block is built without the private transactions for as long as the vault of the miner cannot be asked: they stay
// to be mined, and the public ones are mined.
func TestNoPrivateTransactionWhileTheVaultIsDown(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = downVault{}

	env, chain, gp, call := newReceiptWork(t)
	key, sender := env.keys(0)
	tx, err := types.SignTx(types.NewContractCreation(0, new(big.Int), 200_000, new(big.Int), make([]byte, 64)), types.QuorumPrivateTxSigner{}, key)
	require.NoError(t, err)
	gasLeft := gp.Gas()

	env.state.SetTxContext(tx.Hash(), 0)
	env.privateState.SetTxContext(tx.Hash(), 0)
	err, _ = env.commitTransaction(tx, chain, common.Address{}, gp)
	var unreachable *private.UnreachableError
	require.True(t, errors.As(err, &unreachable), "have %v", err)
	require.Zero(t, env.state.GetNonce(sender), "the sender can send it again")
	require.Equal(t, gasLeft, gp.Gas())
	require.Zero(t, env.header.GasUsed)
	require.Empty(t, env.txs)

	public := call(1, 100_000, common.Address{0xaa}, 0)
	env.state.SetTxContext(public.Hash(), 0)
	env.privateState.SetTxContext(public.Hash(), 0)
	err, _ = env.commitTransaction(public, chain, common.Address{}, gp)
	require.NoError(t, err)
	require.Len(t, env.txs, 1)
}

// countingVault is a blackbox which cannot be reached, and says how often it was asked.
type countingVault struct {
	stubVault
	asked *int
}

func (v countingVault) Get(hash []byte) ([]byte, error) {
	*v.asked++
	return downVault{}.Get(hash)
}

// A vault which hangs takes seconds to fail: a block asks it once, however many private transactions wait.
func TestOneQuestionToADownVaultABlock(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	asked := 0
	private.VaultInstance = countingVault{asked: &asked}

	env, chain, gp, call := newReceiptWork(t)
	env.gasPool = gp
	pending := map[common.Address][]*types.Transaction{}
	for i := 0; i < 3; i++ {
		key, sender := env.keys(i)
		tx, err := types.SignTx(types.NewContractCreation(0, new(big.Int), 200_000, new(big.Int), make([]byte, 64)), types.QuorumPrivateTxSigner{}, key)
		require.NoError(t, err)
		pending[sender] = []*types.Transaction{tx}
	}
	public := call(3, 100_000, common.Address{0xaa}, 0)
	_, sender := env.keys(3)
	pending[sender] = []*types.Transaction{public}

	env.signer = types.LatestSigner(env.chainConfig)
	env.commitTransactions(new(event.Feed), types.NewTransactionsByPriceAndNonce(env.signer, pending, env.header.BaseFee), chain, common.Address{})

	require.Equal(t, 1, asked)
	require.Len(t, env.txs, 1, "the public transaction")
	require.Equal(t, public.Hash(), env.txs[0].Hash())
}
