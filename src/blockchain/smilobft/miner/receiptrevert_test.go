package miner

import (
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	lru "github.com/hashicorp/golang-lru"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// stateWork is the code of a contract which changes the state in every way a transaction can, and then logs: it clears a slot
// (a refund), writes a new one and a transient one, sends value to a new account, creates a child which destroys itself,
// calls a contract which destroys itself, creates one with CREATE2, and logs 128 KiB as often as the first word of the call
// data says (a creation has no call data: fromData false, and the number is times).
func stateWork(times byte, fromData bool) []byte {
	// SSTORE(0,0), SSTORE(1,42), TSTORE(0,7)
	c := common.FromHex("6000600055602a600155600760025d")
	// CALL(to 0x5, value 1); CREATE of a child which destroys itself; CALL(to 0x4001, which destroys itself)
	c = append(c, common.FromHex("6000600060006000600561123461fffff150")...)
	c = append(c, common.FromHex("63615678ff6000526004601c6003f050")...)
	c = append(c, common.FromHex("6000600060006000600061400162030000f150")...)
	// CREATE2 of an empty contract, the salt as the number of logs
	c = append(c, common.FromHex("6460016000f3600052")...)
	number := []byte{0x60, times}
	if fromData {
		number = common.FromHex("600035")
	}
	c = append(append(c, number...), common.FromHex("6005601b6002f550")...)
	c = append(c, number...)
	// the loop of the logs: LOG0(0, 128 KiB), count down
	loop := byte(len(c))
	c = append(c, common.FromHex("5b620200006000a06001900380")...)
	return append(c, 0x60, loop, 0x57, 0x00)
}

type revertWork struct {
	*Work
	gp *core.GasPool
}

// A transaction which is refused for its receipt leaves the block as one in which it never ran: the public and the private
// state, the receipts and the gas of what follows are the same.
func TestRefusedTransactionIsAsIfItNeverRan(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()

	for _, smiloPayOff := range []bool{false, true} {
		config := *params.AllEthashProtocolChanges
		config.IsSmilo, config.NoSmiloPay, config.IsGas = true, smiloPayOff, true
		config.IstanbulBlock, config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int), new(big.Int)
		config.TerminalTotalDifficulty, config.TerminalTotalDifficultyPassed = new(big.Int), true
		config.ShanghaiTime, config.CancunTime, config.PragueTime = zero(0), zero(0), zero(0)

		logger, destroyed := common.Address{0xbb}, common.BytesToAddress([]byte{0x40, 0x01})
		alloc := core.GenesisAlloc{
			logger:    {Code: stateWork(0, true), Balance: big.NewInt(1000), Storage: map[common.Hash]common.Hash{{}: {31: 1}}},
			destroyed: {Code: common.FromHex("619999ff"), Balance: big.NewInt(77)},
		}
		var keys []*ecdsa.PrivateKey
		for i := 0; i < 11; i++ {
			k, _ := crypto.ToECDSA(crypto.Keccak256([]byte{byte(i), 9}))
			keys = append(keys, k)
			alloc[crypto.PubkeyToAddress(k.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
		}
		db := rawdb.NewMemoryDatabase()
		gspec := core.Genesis{Config: &config, GasLimit: 500_000_000, Alloc: alloc, BaseFee: big.NewInt(1)}
		genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		chain, err := core.NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
		require.NoError(t, err)

		mk := func() revertWork {
			pub, priv, err := chain.StateAt(genesis.Root())
			require.NoError(t, err)
			nf, _ := lru.New(10)
			header := &types.Header{ParentHash: genesis.Hash(), Number: big.NewInt(1), GasLimit: 500_000_000, Time: genesis.Time() + 1, Difficulty: big.NewInt(0), BaseFee: big.NewInt(0), ExcessBlobGas: new(uint64), BlobGasUsed: new(uint64)}
			return revertWork{&Work{chainConfig: &config, state: pub, privateState: priv, header: header, neverFit: nf}, new(core.GasPool).AddGas(header.GasLimit)}
		}
		signer := types.LatestSigner(&config)
		sign := func(k int, data types.TxData) *types.Transaction {
			tx, err := types.SignTx(types.NewTx(data), signer, keys[k])
			require.NoError(t, err)
			return tx
		}
		price := big.NewInt(5)
		call := func(k int, to common.Address, n int64, value int64) *types.Transaction {
			return sign(k, &types.LegacyTx{Gas: 150_000_000, GasPrice: price, To: &to, Value: big.NewInt(value), Data: common.BigToHash(big.NewInt(n)).Bytes()})
		}
		commit := func(w revertWork, tx *types.Transaction) error {
			w.state.SetTxContext(tx.Hash(), w.tcount)
			w.privateState.SetTxContext(tx.Hash(), w.tcount)
			err, _ := w.commitTransaction(tx, chain, common.Address{0xc0}, w.gp)
			if err == nil {
				w.tcount++
			}
			return err
		}

		// the transactions which are refused, each with 12.5 MiB of logs
		large := map[string]*types.Transaction{
			"call":     call(0, logger, 100, 3),
			"creation": sign(1, &types.LegacyTx{Gas: 150_000_000, GasPrice: price, Value: big.NewInt(1000), Data: stateWork(100, false)}),
		}
		auth, err := types.SignSetCode(keys[10], types.SetCodeAuthorization{ChainID: *uint256.MustFromBig(config.ChainID), Address: logger, Nonce: 0})
		require.NoError(t, err)
		large["setcode"] = sign(2, &types.SetCodeTx{ChainID: uint256.MustFromBig(config.ChainID), Gas: 150_000_000, GasFeeCap: uint256.NewInt(5), GasTipCap: uint256.NewInt(1),
			To: crypto.PubkeyToAddress(keys[10].PublicKey), Data: common.BigToHash(big.NewInt(100)).Bytes(), AuthList: []types.SetCodeAuthorization{auth}, Value: uint256.NewInt(1000)})
		// a private creation this node is a party to
		private.VaultInstance = stubVault(stateWork(100, false))
		ptx, err := types.SignTx(types.NewContractCreation(0, new(big.Int), 150_000_000, new(big.Int), make([]byte, 64)), types.QuorumPrivateTxSigner{}, keys[3])
		require.NoError(t, err)
		large["private"] = ptx

		follow := []*types.Transaction{
			call(4, common.HexToAddress("0x1234"), 0, 7),
			call(5, destroyed, 0, 1),
			call(6, logger, 1, 2), // runs everything once, with 128 KiB of logs
			call(7, crypto.PubkeyToAddress(keys[10].PublicKey), 0, 9),
		}
		for _, name := range []string{"call", "creation", "setcode", "private"} {
			for _, order := range []string{"refused first", "refused in the middle"} {
				with, without := mk(), mk()
				if order == "refused in the middle" {
					require.NoError(t, commit(with, follow[2]))
					require.NoError(t, commit(without, follow[2]))
				}
				require.Equal(t, errReceiptsFull, commit(with, large[name]), "%s, %s", name, order)
				rest := follow
				if order == "refused in the middle" {
					rest = []*types.Transaction{follow[0], follow[1], follow[3]}
				}
				for _, tx := range rest {
					require.NoError(t, commit(with, tx), name)
					require.NoError(t, commit(without, tx), name)
				}
				for _, r := range with.receipts {
					require.Equal(t, types.ReceiptStatusSuccessful, r.Status, "%s, %s: the transactions which follow run", name, order)
				}
				what := fmt.Sprintf("%s, %s, without SmiloPay %v", name, order, smiloPayOff)
				require.Equal(t, without.state.IntermediateRoot(true), with.state.IntermediateRoot(true), "public state: %s", what)
				require.Equal(t, without.privateState.IntermediateRoot(true), with.privateState.IntermediateRoot(true), "private state: %s", what)
				a, err := rlp.EncodeToBytes(with.receipts)
				require.NoError(t, err)
				b, err := rlp.EncodeToBytes(without.receipts)
				require.NoError(t, err)
				require.Equal(t, b, a, "receipts: %s", what)
				require.Equal(t, without.header.GasUsed, with.header.GasUsed, "gas used: %s", what)
				require.Equal(t, without.gp.Gas(), with.gp.Gas(), "gas pool: %s", what)
			}
		}
		chain.Stop()
	}
}
