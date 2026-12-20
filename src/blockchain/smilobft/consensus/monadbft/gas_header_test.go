package monadbft

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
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
	s := newScene(t, 4)
	b := s.h.hosts[0].b
	chain := stubChain{h: s.rec.fakeHost}
	good := s.happy(1).blocks[1]
	headertest.Rules(t, testChainConfig, s.h.genesis.Header(), good.Header(), func(config *params.ChainConfig, header *types.Header) error {
		return b.verifyHeader(withConfig{chain, config}, header, nil)
	})
}

// A proposal is verified by its insert without the head: it is refused there, before it is executed.
func TestProposalWithoutBaseFeeIsRefused(t *testing.T) {
	s := newScene(t, 4)
	extra := s.happy(1).blocks[1].Header().Extra
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	addr := crypto.PubkeyToAddress(key.PublicKey)
	validators := []common.Address{addr, {2}, {3}, {4}}
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, MonadBFT: &params.MonadBFTConfig{Validators: validators, RoundTimeout: 500}}
	gspec := core.Genesis{Config: cfg, GasLimit: testGasLimit, Difficulty: big.NewInt(1), Mixhash: types.MonadDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db := rawdb.NewMemoryDatabase()
	defer db.Close()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	b, err := New(cfg.MonadBFT, key, db, "")
	require.NoError(t, err)
	chain, err := core.NewBlockChain(db, nil, cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	header := &types.Header{ParentHash: genesis.Hash(), UncleHash: types.EmptyUncleHash, Number: big.NewInt(1), GasLimit: genesis.GasLimit(),
		Time: genesis.Time() + 10, Difficulty: big.NewInt(1), MixDigest: types.MonadDigest, Coinbase: addr, Extra: extra}
	header = headertest.WithoutBaseFee(t, cfg, genesis.Header(), header)
	headertest.CheckRefused(t, chain.InsertBlockWithoutSetHead(types.NewBlockWithHeader(header)))
}
