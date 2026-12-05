package test

import (
	"context"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0120"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
)

// SmiloPay: the gas which transactions pay goes to the Autonity contract of a Tendermint chain (the
// contract hands it out to the stake, see docs/fees.md). The test sends transfers with a gas price
// from validators and checks that the contract and the liquid contracts of the validators hold what the
// mined transactions paid: the genesis gives them nothing, and nothing else sends them coin.
func TestACGasFeesReachTheContract(t *testing.T) {
	const transfers = 3
	gasPrice := big.NewInt(2_000_000_000)
	recipient := common.HexToAddress("0xf00d000000000000000000000000000000000001")

	var (
		mu     sync.Mutex
		sent   []common.Hash
		sentAt = map[string]bool{}
	)
	// every validator sends the transfers once, at its own block 3: all of them pay gas
	sender := func(index string) hook {
		return func(block *types.Block, validator *testNode, tCase *testCase, currentTime time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			if block.NumberU64() < 3 || sentAt[index] {
				return nil
			}
			sentAt[index] = true
			client, err := ethclient.Dial("http://127.0.0.1:" + itoa(validator.rpcPort))
			if err != nil {
				return err
			}
			defer client.Close()
			ctx := context.Background()
			chainID, err := client.ChainID(ctx)
			if err != nil {
				return err
			}
			from := crypto.PubkeyToAddress(validator.privateKey.PublicKey)
			nonce, err := client.PendingNonceAt(ctx, from)
			if err != nil {
				return err
			}
			for i := 0; i < transfers; i++ {
				tx, err := types.SignTx(types.NewTransaction(nonce+uint64(i), recipient, big.NewInt(1), 21000, gasPrice, nil),
					types.NewEIP155Signer(chainID), validator.privateKey)
				if err != nil {
					return err
				}
				if err := client.SendTransaction(ctx, tx, bind.PrivateTxArgs{}); err != nil {
					return err
				}
				sent = append(sent, tx.Hash())
			}
			return nil
		}
	}

	testCase := &testCase{
		name:          "gas fees reach the contract",
		numValidators: 4,
		numBlocks:     12,
		afterHooks:    map[string]hook{"V0": sender("V0"), "V1": sender("V1")},
		finalAssert: func(t *testing.T, validators map[string]*testNode) {
			chain := validators["V2"].service.BlockChain()
			head := chain.CurrentBlock().NumberU64()

			// what the mined transactions paid, from the receipts of the chain
			paid := new(big.Int)
			mined := 0
			for number := uint64(1); number <= head; number++ {
				block := chain.GetBlockByNumber(number)
				receipts := chain.GetReceiptsByHash(block.Hash())
				for i, tx := range block.Transactions() {
					if tx.To() != nil && *tx.To() == recipient {
						mined++
						paid.Add(paid, new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(receipts[i].GasUsed)))
					}
				}
			}
			mu.Lock()
			total := len(sent)
			mu.Unlock()
			require.Equal(t, 2*transfers, total, "the validators sent their transfers")
			require.Equal(t, total, mined, "every transfer was mined")
			require.True(t, paid.Sign() > 0)

			// The contract keeps what was paid since the last epoch and hands the rest out at the end of an epoch: the
			// self bonded part to the treasury of each validator, the rest to its liquid contract (0.12.0). The
			// contract counts what it handed out (the stakes of this test are equal and the fees divide by them, so nothing is left over by the rounding).
			st, _, err := chain.State()
			require.NoError(t, err)
			held := new(big.Int).Set(st.GetBalance(autonity.AutonityContractAddress))
			reader := interact(validators["V2"].rpcPort)
			defer reader.close()
			redistributed, err := reader.call(head).totalRedistributed()
			require.NoError(t, err)
			held.Add(held, redistributed)
			t.Logf("paid by the transactions %v, held by the contract %v, redistributed %v", paid, st.GetBalance(autonity.AutonityContractAddress), redistributed)
			require.Equal(t, paid.String(), held.String(), "the gas paid reaches the contract, which hands it to the stake (what it holds and what it handed out)")
		},
	}
	runTest(t, testCase)
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }
