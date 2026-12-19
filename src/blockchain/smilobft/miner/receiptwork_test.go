package miner

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	lru "github.com/hashicorp/golang-lru"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// receiptWork is the work of one block, on a chain with a contract which logs and six funded accounts.
type receiptWork struct {
	*Work
	accounts []*ecdsa.PrivateKey
}

func (w *receiptWork) keys(i int) (*ecdsa.PrivateKey, common.Address) {
	return w.accounts[i], crypto.PubkeyToAddress(w.accounts[i].PublicKey)
}

// call is a transaction of account i to the address, with the number of logs in the call data.
type receiptCall func(i int, gas uint64, to common.Address, logs int64) *types.Transaction

func newReceiptWork(t *testing.T) (*receiptWork, *core.BlockChain, *core.GasPool, receiptCall) {
	config := *params.AllEthashProtocolChanges
	config.IsSmilo, config.NoSmiloPay, config.IsGas = true, true, true

	// logs 128 KiB of memory as often as the first word of the call data says
	code := common.FromHex("6000355b620200006000a06001900380600357" + "00")
	alloc := core.GenesisAlloc{{0xbb}: {Code: code, Balance: new(big.Int)}}
	work := &receiptWork{}
	for i := 0; i < 6; i++ {
		key, _ := crypto.GenerateKey()
		work.accounts = append(work.accounts, key)
		alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
	}
	db := rawdb.NewMemoryDatabase()
	gspec := core.Genesis{Config: &config, GasLimit: 300_000_000, Alloc: alloc}
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(chain.Stop)

	public, private, err := chain.StateAt(genesis.Root())
	require.NoError(t, err)
	neverFit, _ := lru.New(neverFitKept)
	header := &types.Header{ParentHash: genesis.Hash(), Number: big.NewInt(1), GasLimit: 300_000_000, Time: genesis.Time() + 1, Difficulty: big.NewInt(1), BaseFee: big.NewInt(0)}
	work.Work = &Work{chainConfig: &config, state: public, privateState: private, header: header, neverFit: neverFit}
	signer := types.LatestSigner(&config)
	call := func(i int, gas uint64, to common.Address, logs int64) *types.Transaction {
		tx, err := types.SignTx(types.NewTransaction(0, to, new(big.Int), gas, new(big.Int), common.BigToHash(big.NewInt(logs)).Bytes()), signer, work.accounts[i])
		require.NoError(t, err)
		return tx
	}
	return work, chain, new(core.GasPool).AddGas(header.GasLimit), call
}

// stubVault is a blackbox which gives the same payload for every hash: this node is a party to all of them.
type stubVault []byte

func (s stubVault) Get([]byte) ([]byte, error)                          { return s, nil }
func (s stubVault) Post([]byte, string, []string) ([]byte, error)       { return nil, nil }
func (s stubVault) StoreRaw([]byte, string) ([]byte, error)             { return nil, nil }
func (s stubVault) PostRawTransaction([]byte, []string) ([]byte, error) { return nil, nil }
