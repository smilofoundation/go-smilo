package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The London fork (EIP-1559: base fee, fee cap and tip) is in the code and off in every network of
// go-smilo (params/forks_inactive_test.go). These are go-ethereum's checks of a block which has a
// transaction with bad fee fields, with the fork on in a config of the test: what the state
// transition refuses before anything is paid, so that SmiloPay is not asked.
func TestStateProcessorLondonErrors(t *testing.T) {
	var (
		config = &params.ChainConfig{
			ChainID:             big.NewInt(1),
			HomesteadBlock:      big.NewInt(0),
			EIP150Block:         big.NewInt(0),
			EIP155Block:         big.NewInt(0),
			EIP158Block:         big.NewInt(0),
			ByzantiumBlock:      big.NewInt(0),
			ConstantinopleBlock: big.NewInt(0),
			PetersburgBlock:     big.NewInt(0),
			IstanbulBlock:       big.NewInt(0),
			MuirGlacierBlock:    big.NewInt(0),
			BerlinBlock:         big.NewInt(0),
			LondonBlock:         big.NewInt(0),
			IsGas:               true, // without it a transaction with a fee is refused before the fee checks
			Ethash:              new(params.EthashConfig),
		}
		signer     = types.LatestSigner(config)
		testKey, _ = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	)
	mkDynamicTx := func(nonce uint64, to common.Address, gasLimit uint64, gasTipCap, gasFeeCap *big.Int) *types.Transaction {
		tx, _ := types.SignTx(types.NewTx(&types.DynamicFeeTx{
			Nonce:     nonce,
			GasTipCap: gasTipCap,
			GasFeeCap: gasFeeCap,
			Gas:       gasLimit,
			To:        &to,
			Value:     big.NewInt(0),
		}), signer, testKey)
		return tx
	}
	var (
		db    = rawdb.NewMemoryDatabase()
		gspec = &Genesis{
			Config: config,
			Alloc: GenesisAlloc{
				common.HexToAddress("0x71562b71999873DB5b286dF957af199Ec94617F7"): GenesisAccount{
					Balance: big.NewInt(1000000000000000000), // 1 ether
				},
			},
		}
		genesis       = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		blockchain, _ = NewBlockChain(db, nil, gspec.Config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	)
	defer blockchain.Stop()
	tooBigNumber := new(big.Int).Lsh(common.Big1, 256) // 2^256: one more than the largest value

	for i, tt := range []struct {
		txs  []*types.Transaction
		want string
	}{
		{ // ErrFeeCapTooLow
			txs: []*types.Transaction{
				mkDynamicTx(0, common.Address{}, params.TxGas, big.NewInt(0), big.NewInt(0)),
			},
			want: "could not apply tx 0 [0xc4ab868fef0c82ae0387b742aee87907f2d0fc528fc6ea0a021459fb0fc4a4a8]: max fee per gas less than block base fee: address 0x71562b71999873DB5b286dF957af199Ec94617F7, maxFeePerGas: 0, baseFee: 875000000",
		},
		{ // ErrTipVeryHigh
			txs: []*types.Transaction{
				mkDynamicTx(0, common.Address{}, params.TxGas, tooBigNumber, big.NewInt(1)),
			},
			want: "could not apply tx 0 [0x15b8391b9981f266b32f3ab7da564bbeb3d6c21628364ea9b32a21139f89f712]: max priority fee per gas higher than 2^256-1: address 0x71562b71999873DB5b286dF957af199Ec94617F7, maxPriorityFeePerGas bit length: 257",
		},
		{ // ErrFeeCapVeryHigh
			txs: []*types.Transaction{
				mkDynamicTx(0, common.Address{}, params.TxGas, big.NewInt(1), tooBigNumber),
			},
			want: "could not apply tx 0 [0x48bc299b83fdb345c57478f239e89814bb3063eb4e4b49f3b6057a69255c16bd]: max fee per gas higher than 2^256-1: address 0x71562b71999873DB5b286dF957af199Ec94617F7, maxFeePerGas bit length: 257",
		},
		{ // ErrTipAboveFeeCap
			txs: []*types.Transaction{
				mkDynamicTx(0, common.Address{}, params.TxGas, big.NewInt(2), big.NewInt(1)),
			},
			want: "could not apply tx 0 [0xf987a31ff0c71895780a7612f965a0c8b056deb54e020bb44fa478092f14c9b4]: max priority fee per gas higher than max fee per gas: address 0x71562b71999873DB5b286dF957af199Ec94617F7, maxPriorityFeePerGas: 2, maxFeePerGas: 1",
		},
	} {
		block := GenerateBadBlock(genesis, ethash.NewFaker(), tt.txs, gspec.Config)
		_, err := blockchain.InsertChain(types.Blocks{block})
		if err == nil {
			t.Fatalf("test %d: block imported without errors", i)
		}
		if have, want := err.Error(), tt.want; have != want {
			t.Errorf("test %d:\nhave \"%v\"\nwant \"%v\"\n", i, have, want)
		}
	}
}
