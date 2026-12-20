package raft

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559/headertest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// withConfig is the chain with another configuration.
type withConfig struct {
	stubChain
	config *params.ChainConfig
}

func (c withConfig) Config() *params.ChainConfig { return c.config }

// The gas limit, the gas used and the base fee of a header are bounded by its parent.
func TestVerifyHeaderGasAndBaseFee(t *testing.T) {
	b, c := oneMember(t)
	parent := c.head()
	good := signed(t, b, parent, nil)
	headertest.Rules(t, testChainConfig, parent.Header(), good.Header(), func(config *params.ChainConfig, header *types.Header) error {
		return b.verifyHeader(withConfig{stubChain{c: c}, config}, header, nil)
	})
}

// A member which imports the block refuses it, before it is executed.
func TestImportRefusesALondonBlockWithoutBaseFee(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	addr := crypto.PubkeyToAddress(key.PublicKey)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, Raft: &params.RaftConfig{Members: []params.RaftMember{addr}}}
	gspec := core.Genesis{Config: cfg, GasLimit: testGasLimit, Difficulty: big.NewInt(1), Mixhash: types.RaftDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db := rawdb.NewMemoryDatabase()
	defer db.Close()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	b, err := New(cfg.Raft, key, db, t.TempDir())
	require.NoError(t, err)
	chain, err := core.NewBlockChain(db, nil, cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	header := &types.Header{ParentHash: genesis.Hash(), UncleHash: types.EmptyUncleHash, Number: big.NewInt(1), GasLimit: genesis.GasLimit(),
		Time: genesis.Time() + 10, Difficulty: big.NewInt(1), MixDigest: types.RaftDigest, Coinbase: addr, Extra: make([]byte, types.BFTExtraVanity+crypto.SignatureLength)}
	header = headertest.WithoutBaseFee(t, cfg, genesis.Header(), header)
	_, err = chain.InsertChain(types.Blocks{types.NewBlockWithHeader(header)})
	headertest.CheckRefused(t, err)
}
