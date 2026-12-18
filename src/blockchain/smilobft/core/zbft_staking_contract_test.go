package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// callForwarder is the code of a contract which calls the staking account with its own calldata and the value it was given (`op` is the
// opcode: 0xf1 CALL, 0xf4 DELEGATECALL, 0xf2 CALLCODE) and returns the result of the call (1 or 0) as a word. It is the smallest pool: a
// contract which holds the stake of its depositors.
func callForwarder(op byte) []byte {
	code := []byte{0x36, 0x60, 0x00, 0x60, 0x00, 0x37} // calldatacopy(0, 0, calldatasize)
	code = append(code, 0x60, 0x00, 0x60, 0x00)        // retSize, retOffset
	code = append(code, 0x36, 0x60, 0x00)              // argsSize, argsOffset
	if op != 0xf4 {
		code = append(code, 0x34) // value
	}
	code = append(code, 0x73)
	code = append(code, staking.Address.Bytes()...)
	code = append(code, 0x62, 0x17, 0xd7, 0x84, op) // gas 1,562,500 (the call takes what it needs)
	code = append(code, 0x60, 0x00, 0x52, 0x60, 0x20, 0x60, 0x00, 0xf3)
	return code
}

// A contract is a staker: the stake is bonded under its address, the proof of possession is made for that address, the coin of a claim goes
// to the contract (no code of it runs), and the same contract called by DELEGATECALL bonds nothing (the staking account has no code, so the
// call succeeds and does nothing). This is what a pool of small holders is made of: the chain knows one staker, the contract.
func TestZBFTAContractCanBeAStaker(t *testing.T) {
	cfgZ := zbftTestConfig(t, 4)
	cfgZ.UnbondingPeriod = 3
	chainCfg := &params.ChainConfig{
		ChainID: big.NewInt(61), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0),
		ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), ZBFT: cfgZ,
	}
	user, err := crypto.GenerateKey()
	require.NoError(t, err)
	userAddr := crypto.PubkeyToAddress(user.PublicKey)
	pool, viaDelegate := common.HexToAddress("0x9001"), common.HexToAddress("0x9002")
	bk, err := blst.RandKey()
	require.NoError(t, err)
	key := bk.PublicKey().Marshal()
	pop := bk.POPProof(staking.POPMessage(big.NewInt(61), pool, key)).Marshal() // made for the address of the contract
	bk2, err := blst.RandKey()
	require.NoError(t, err)
	key2 := bk2.PublicKey().Marshal()
	pop2 := bk2.POPProof(staking.POPMessage(big.NewInt(61), viaDelegate, key2)).Marshal()

	funds := new(big.Int).Mul(big.NewInt(1e18), big.NewInt(1000))
	g := &Genesis{Config: chainCfg, GasLimit: 190_000_000, Alloc: types.GenesisAlloc{
		userAddr:    {Balance: funds},
		pool:        {Code: callForwarder(0xf1)},
		viaDelegate: {Code: callForwarder(0xf4)},
	}}
	db := rawdb.NewMemoryDatabase()
	genesis := g.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	signer := types.LatestSignerForChainID(big.NewInt(61))
	seat := int64(1000)
	nonce := uint64(0)
	send := func(b *BlockGen, to common.Address, value int64, input []byte) {
		tx, err := types.SignNewTx(user, signer, &types.LegacyTx{Nonce: nonce, GasPrice: big.NewInt(0), Gas: 3_000_000, To: &to, Value: big.NewInt(value), Data: input})
		require.NoError(t, err)
		nonce++
		b.AddTx(tx)
	}
	engine := ethash.NewFaker()
	blocks, receipts := GenerateChain(chainCfg, genesis, engine, db, 8, func(i int, b *BlockGen) {
		b.SetMixDigest(common.Hash{})
		switch i {
		case 0: // the contract bonds two seats with the coin of the depositor
			send(b, pool, 2*seat, bondInput(key, pop))
		case 1: // the contract unbonds one seat
			send(b, pool, 0, unbondInput(1))
		case 2: // a bond with a right proof through DELEGATECALL: the call succeeds and does nothing, the coin stays with the contract
			send(b, viaDelegate, 2*seat, bondInput(key2, pop2))
		case 4: // the claim, due now: the coin goes to the contract
			send(b, pool, 0, []byte{vm.StakingOpClaim})
		}
	})
	chainDB := rawdb.NewMemoryDatabase()
	g.MustCommit(chainDB, triedb.NewDatabase(chainDB, triedb.HashDefaults))
	chain, err := NewBlockChain(chainDB, nil, chainCfg, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)
	for _, i := range []int{0, 1, 2, 4} {
		require.Equal(t, types.ReceiptStatusSuccessful, receipts[i][0].Status, "block %d: the contract ends without a revert", i)
	}
	at := func(n int) (*stakingView, error) {
		st, _, err := chain.StateAt(blocks[n].Root())
		if err != nil {
			return nil, err
		}
		return &stakingView{pool: staking.Seats(st, pool), user: staking.Seats(st, userAddr), delegate: staking.Seats(st, viaDelegate),
			poolBalance: st.GetBalance(pool).ToBig(), held: st.GetBalance(staking.Address).ToBig(), totals: staking.ReadTotals(st)}, nil
	}
	v, err := at(0)
	require.NoError(t, err)
	require.Equal(t, uint64(2), v.pool, "the staker of the chain is the contract")
	require.Zero(t, v.user, "not the depositor")
	require.Zero(t, v.poolBalance.Sign(), "the coin went on to the staking account")
	v, _ = at(1)
	require.Equal(t, uint64(1), v.pool)
	require.Equal(t, big.NewInt(seat), v.totals.Unbonding)
	v, _ = at(2)
	require.Equal(t, uint64(1), v.pool)
	require.Zero(t, v.delegate, "a DELEGATECALL does not bond")
	require.Equal(t, big.NewInt(2*seat), st2balance(t, chain, blocks[2], viaDelegate), "the coin stayed with the contract")
	require.Equal(t, big.NewInt(seat), v.totals.Unbonding)
	v, _ = at(4)
	require.Equal(t, big.NewInt(seat), v.poolBalance, "the claim pays the contract")
	require.Zero(t, v.totals.Unbonding.Sign())
	// the chain gives the contract nothing to read: its seats, its debt after a penalty are state of the staking account which only a call
	// of the account can read, and the operations of the account have no read of them (the one read is the price of the oracle)
}

type stakingView struct {
	pool, user, delegate uint64
	poolBalance, held    *big.Int
	totals               staking.Totals
}

func st2balance(t *testing.T, chain *BlockChain, block *types.Block, a common.Address) *big.Int {
	st, _, err := chain.StateAt(block.Root())
	require.NoError(t, err)
	return st.GetBalance(a).ToBig()
}
