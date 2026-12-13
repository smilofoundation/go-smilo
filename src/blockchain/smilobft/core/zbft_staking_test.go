package core

import (
	"github.com/ethereum/go-ethereum/common"
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// bondInput is the input of a first bond: the flag, the key, the proof, the enode.
func bondInput(key, pop []byte, enodeURL string) []byte {
	in := []byte{vm.StakingOpBond, 1}
	in = append(in, key...)
	in = append(in, pop...)
	in = append(in, byte(len(enodeURL)>>8), byte(len(enodeURL)))
	return append(in, enodeURL...)
}

func unbondInput(seats uint64) []byte {
	in := []byte{vm.StakingOpUnbond, 0, 0, 0, 0, 0, 0, 0, 0}
	new(big.Int).SetUint64(seats).FillBytes(in[1:])
	return in
}

// The staking account takes transactions: bond, unbond and claim through the EVM, on a chain which executes blocks. What the
// account holds is what the state transitions leave, and a refused call leaves nothing.
func TestZBFTStakingThroughTheEVM(t *testing.T) {
	cfgZ := zbftTestConfig(t, 4)
	cfgZ.UnbondingPeriod = 3
	chainCfg := &params.ChainConfig{
		ChainID: big.NewInt(61), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0),
		ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), ZBFT: cfgZ,
	}
	user, err := crypto.GenerateKey()
	require.NoError(t, err)
	userAddr := crypto.PubkeyToAddress(user.PublicKey)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	key := bk.PublicKey().Marshal()
	pop := bk.POPProof(staking.POPMessage(big.NewInt(61), userAddr, key)).Marshal()
	nk, _ := crypto.GenerateKey()
	url := enode.AppendConsensusEndpoint("127.0.0.1", "30099", enode.NewV4(&nk.PublicKey, net.ParseIP("127.0.0.1"), 31099, 31099).URLv4())

	funds := new(big.Int).Mul(big.NewInt(1e18), big.NewInt(1000))
	g := &Genesis{Config: chainCfg, GasLimit: 190_000_000, Alloc: types.GenesisAlloc{userAddr: {Balance: funds}}}
	db := rawdb.NewMemoryDatabase()
	genesis := g.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	signer := types.LatestSignerForChainID(big.NewInt(61))
	seat := int64(1000)
	nonce := uint64(0)
	send := func(b *BlockGen, value int64, input []byte) {
		tx, err := types.SignNewTx(user, signer, &types.LegacyTx{Nonce: nonce, GasPrice: big.NewInt(0), Gas: 500_000, To: &staking.Address, Value: big.NewInt(value), Data: input})
		require.NoError(t, err)
		nonce++
		b.AddTx(tx)
	}
	engine := ethash.NewFaker()
	blocks, receipts := GenerateChain(chainCfg, genesis, engine, db, 8, func(i int, b *BlockGen) {
		b.SetMixDigest(common.Hash{}) // the engine of this test is the faker: its blocks are not ZBFT blocks
		switch i {
		case 0: // bond two seats
			send(b, 2*seat, bondInput(key, pop, url))
		case 1: // half a seat: refused, the coin stays with the sender
			send(b, 500, bondInput(nil, nil, ""))
		case 2: // a plain transfer with no operation: refused, no donation
			send(b, 7, nil)
		case 3: // unbond one seat
			send(b, 0, unbondInput(1))
		case 4: // claim: not due yet (block 4 + 3)
			send(b, 0, []byte{vm.StakingOpClaim})
		case 6: // claim: due at block 7
			send(b, 0, []byte{vm.StakingOpClaim})
		case 7: // a value with a claim: refused
			send(b, 1, []byte{vm.StakingOpClaim})
		}
	})
	// the chain takes the blocks on its own database (the blocks were made on another one)
	chainDB := rawdb.NewMemoryDatabase()
	g.MustCommit(chainDB, triedb.NewDatabase(chainDB, triedb.HashDefaults))
	chain, err := NewBlockChain(chainDB, nil, chainCfg, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	statusOf := func(block int) uint64 { return receipts[block][0].Status }
	require.Equal(t, types.ReceiptStatusSuccessful, statusOf(0))
	require.Equal(t, types.ReceiptStatusFailed, statusOf(1), "half a seat")
	require.Equal(t, types.ReceiptStatusFailed, statusOf(2), "a transfer with no operation")
	require.Equal(t, types.ReceiptStatusSuccessful, statusOf(3))
	require.Equal(t, types.ReceiptStatusFailed, statusOf(4), "claim before it is due")
	require.Equal(t, types.ReceiptStatusSuccessful, statusOf(6))
	require.Equal(t, types.ReceiptStatusFailed, statusOf(7), "claim with a value")
	// the logs of a bond
	require.Len(t, receipts[0][0].Logs, 1)
	require.Equal(t, staking.Address, receipts[0][0].Logs[0].Address)

	stateAfter := func(n int) (seats uint64, held *big.Int, totals staking.Totals, user *big.Int, nonceOfS uint64) {
		st, _, err := chain.StateAt(blocks[n].Root())
		require.NoError(t, err)
		return staking.Seats(st, userAddr), st.GetBalance(staking.Address).ToBig(), staking.ReadTotals(st), st.GetBalance(userAddr).ToBig(), st.GetNonce(staking.Address)
	}
	stake := int64(10 * 1000) // the genesis stake: 1+2+3+4 seats
	// after the bond
	seats, held, totals, bal, n := stateAfter(0)
	require.Equal(t, uint64(2), seats)
	require.Equal(t, big.NewInt(stake+2*seat), held)
	require.Equal(t, big.NewInt(stake+2*seat), new(big.Int).Add(totals.Bonded, totals.Unbonding))
	require.Equal(t, new(big.Int).Sub(funds, big.NewInt(2*seat)), bal)
	require.Equal(t, uint64(1), n)
	// refused calls change nothing (the coin goes back with the revert)
	for _, i := range []int{1, 2} {
		seats, held, _, bal, _ = stateAfter(i)
		require.Equal(t, uint64(2), seats)
		require.Equal(t, big.NewInt(stake+2*seat), held, "block %d", i)
		require.Equal(t, new(big.Int).Sub(funds, big.NewInt(2*seat)), bal, "block %d", i)
	}
	// after the unbond: one seat bonded, one in the queue, the coin still in the account
	seats, held, totals, _, _ = stateAfter(3)
	require.Equal(t, uint64(1), seats)
	require.Equal(t, big.NewInt(stake+2*seat), held)
	require.Equal(t, big.NewInt(stake+seat), totals.Bonded)
	require.Equal(t, big.NewInt(seat), totals.Unbonding)
	// after the claim which is due: the coin is back to the user
	seats, held, totals, bal, _ = stateAfter(6)
	require.Equal(t, uint64(1), seats)
	require.Equal(t, big.NewInt(stake+seat), held)
	require.Zero(t, totals.Unbonding.Sign())
	require.Equal(t, new(big.Int).Sub(funds, big.NewInt(seat)), bal)
	// the balance of the account is at least what it owes, at every block
	for i := range blocks {
		_, held, totals, _, _ = stateAfter(i)
		require.True(t, held.Cmp(new(big.Int).Add(totals.Bonded, totals.Unbonding)) >= 0, "block %d", i)
	}
}
