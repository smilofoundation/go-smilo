package test

import (
	"context"
	"go-smilo/src/blockchain/smilobft/params"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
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
			from := crypto.PubkeyToAddress(validator.nodeKey.PublicKey)
			nonce, err := client.PendingNonceAt(ctx, from)
			if err != nil {
				return err
			}
			for i := 0; i < transfers; i++ {
				tx, err := types.SignTx(types.NewTransaction(nonce+uint64(i), recipient, big.NewInt(1), 21000, gasPrice, nil),
					types.NewEIP155Signer(chainID), validator.nodeKey)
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
			head := chain.CurrentBlock().Number.Uint64()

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

			// The contract keeps what was paid since the last epoch and hands it out at the end of an epoch (Autonity
			// 1.1.1): to the treasury of the proposers and the liquid contracts of the validators, a part is withheld
			// in the pool, a part goes to the oracle voters. The accounts of the validators (their treasuries) pay
			// the gas, so the fees only move between the contract and these accounts and the sum of their balances
			// changes by what the transfers moved out of them: if a fee went anywhere else (the coinbase, nowhere)
			// the sum would not match.
			st, _, err := chain.State()
			require.NoError(t, err)
			genesisState, _, err := chain.StateAt(chain.GetBlockByNumber(0).Root())
			require.NoError(t, err)
			accounts := map[common.Address]struct{}{params.AutonityContractAddress: {}}
			for _, v := range validators {
				accounts[v.address] = struct{}{} // the treasury of a validator is its node address
				accounts[crypto.PubkeyToAddress(v.oracleKey.PublicKey)] = struct{}{}
				val, err := interact(validators["V2"].rpcPort).call(head).getValidator(v.address)
				require.NoError(t, err)
				accounts[val.LiquidStateContract] = struct{}{}
			}
			change := new(big.Int)
			for address := range accounts {
				change.Add(change, st.GetBalance(address).ToBig())
				change.Sub(change, genesisState.GetBalance(address).ToBig())
			}
			moved := new(big.Int)
			for number := uint64(1); number <= head; number++ {
				for _, tx := range chain.GetBlockByNumber(number).Transactions() {
					if tx.To() != nil && *tx.To() == recipient {
						moved.Add(moved, tx.Value())
					}
				}
			}
			t.Logf("paid by the transactions %v, moved to the recipient %v, change of what the accounts hold %v", paid, moved, change)
			require.Equal(t, new(big.Int).Neg(moved).String(), change.String(), "the gas paid stays with the contract and the stake")
		},
	}
	runTest(t, testCase)
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }
