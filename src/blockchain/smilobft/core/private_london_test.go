package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// A private transaction has gas price 0, which is below the base fee of London. A Smilo chain takes it
// all the same, and nobody pays or gets anything for it (#290).
func TestPrivateTransactionWithABaseFee(t *testing.T) {
	const coin = 1_000_000
	cases := []struct {
		name    string
		to      *common.Address
		payload []byte
		config  func(*params.ChainConfig)
	}{
		{name: "call", to: &agreeContract, payload: []byte{1}},
		{name: "call, gas refunded", to: &agreeContract, payload: []byte{1}, config: func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = true, true }},
		{name: "creation", payload: common.FromHex("0x600a600c600039600a6000f3602a60005260206000f3")},
		{name: "failing creation, no gas refunded", payload: common.FromHex("0x60006000fd"), config: func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = true, false }},
		{name: "creation, no gas", payload: []byte{0}, config: func(c *params.ChainConfig) { c.IsGas, c.IsGasRefunded = false, false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, party := range []bool{false, true} {
				payload := []byte{}
				if party {
					payload = c.payload
				}
				result, public := applyOn(t, agreeCase{
					name: c.name, to: c.to, baseFee: params.InitialBaseFee,
					config: func(config *params.ChainConfig) {
						prague(config)
						if c.config != nil {
							c.config(config)
						}
					},
					setup: func(public, _ *state.StateDB) {
						public.SetBalance(agreeCoinbase, uint256.NewInt(coin), big.NewInt(0), tracing.BalanceChangeUnspecified)
					},
				}, &StubPrivateTransactionManager{responses: map[string][]interface{}{"Get": {payload, nil}}}, party)

				require.Empty(t, result.err, "party %v", party)
				assert.Equal(t, uint64(coin), public.GetBalance(agreeCoinbase).Uint64(), "the block producer, party %v", party)
				assert.Equal(t, uint64(params.Ether), public.GetBalance(agreeSender).Uint64(), "the sender, party %v", party)
				assert.Equal(t, uint64(0), result.used, "gas used of the block, party %v", party)
			}
		})
	}
}

// Only a private transaction of a Smilo chain, with no gas price, is below the base fee without harm.
func TestBelowTheBaseFeeIsRefused(t *testing.T) {
	signer := types.QuorumPrivateTxSigner{}
	for _, c := range []struct {
		name    string
		smilo   bool
		private bool
		price   int64
		want    error
	}{
		{name: "public", smilo: true, want: ErrFeeCapTooLow},
		{name: "private on a chain which is not Smilo", private: true, want: ErrFeeCapTooLow},
		{name: "private with a gas price", smilo: true, private: true, price: 1, want: ErrInvalidGasPrice},
	} {
		t.Run(c.name, func(t *testing.T) {
			config := *params.SmiloTestChainConfig
			prague(&config)
			config.IsSmilo = c.smilo
			public, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
			require.NoError(t, err)
			public.SetBalance(agreeSender, uint256.NewInt(params.Ether), big.NewInt(0), tracing.BalanceChangeUnspecified)

			header := &types.Header{Number: big.NewInt(1), Time: 1, Difficulty: big.NewInt(1), GasLimit: agreePool, BaseFee: big.NewInt(params.InitialBaseFee)}
			tx := types.NewTransaction(0, agreeContract, new(big.Int), agreeGas, big.NewInt(c.price), []byte{1})
			if c.private {
				tx.SetPrivate()
				tx = signAgree(t, tx, signer, agreeKey)
			} else {
				tx, err = types.SignTx(tx, types.MakeSigner(&config, header.Number, header.Time), agreeKey)
				require.NoError(t, err)
			}
			coinbase := agreeCoinbase
			_, _, err = ApplyTransaction(&config, nil, &coinbase, new(GasPool).AddGas(agreePool), public, public, header, tx, new(uint64), vm.Config{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want.Error())
		})
	}
}
