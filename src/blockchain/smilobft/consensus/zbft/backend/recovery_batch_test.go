package backend

import (
	"context"
	"crypto/ecdsa"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind/backends"
	"go-smilo/src/blockchain/smilobft/cmn"
	tdmcore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A batch of headers which crosses a recovery fork is verified against the committee of the fork from its block on: a node which syncs
// takes the headers of the epoch of the recovery in one batch, and the committee of the epoch is the one of the old members until the fork.
// The chain has one member, A; from the block 4 the committee is one other member, B (the fork), so the blocks 4 to 6 carry the seal and
// the quorum certificate of B, which the committee of A does not know.
func TestVerifyHeadersAcrossARecoveryFork(t *testing.T) {
	const fork = 4
	genesis, _, _ := getGenesisAndKeys(4)
	z := genesis.Config.ZBFT
	z.Transport = "engine"
	z.TermLength, z.TermFreeze = 150, 100 // the recovery forks need terms
	z.MaxCommitteeSize = 1                // the committee of the genesis epoch is one of the four term keys
	// every staker has one term key: a seal key and its own BLS key (the committee is made of the term keys)
	sealKeys := make([]*ecdsa.PrivateKey, len(z.Stakers))
	termBLS := make([]blst.SecretKey, len(z.Stakers))
	for i := range z.Stakers {
		var err error
		sealKeys[i], err = crypto.GenerateKey()
		require.NoError(t, err)
		termBLS[i], err = blst.RandKey()
		require.NoError(t, err)
		seal := crypto.PubkeyToAddress(sealKeys[i].PublicKey)
		tk := termBLS[i].PublicKey().Marshal()
		msg := staking.TermKeyMessage(genesis.Config.ChainID, 0, z.Stakers[i].Address, seal, tk)
		sig, err := crypto.Sign(crypto.Keccak256(msg), sealKeys[i])
		require.NoError(t, err)
		z.Stakers[i].TermKeys = []params.ZBFTTermKey{{Seal: seal, BLS: tk, POP: termBLS[i].POPProof(msg).Marshal(), SealSig: sig}}
		genesis.Alloc[seal] = core.GenesisAccount{Balance: new(big.Int).SetUint64(uint64(math.Pow10(18)))}
	}
	// the member of the genesis epoch is the one the draw gave: its keys are the ones of engine A
	drawn := genesis.ToBlock(nil).Header().Epoch.Committee.Members[0].Address
	var indexA int
	for i := range sealKeys {
		if crypto.PubkeyToAddress(sealKeys[i].PublicKey) == drawn {
			indexA = i
		}
	}
	// the fork: one member, B, the term key of another staker (its blocks pay that staker)
	indexB := (indexA + 1) % len(sealKeys)
	keyB, consB := sealKeys[indexB], termBLS[indexB]
	addrB := crypto.PubkeyToAddress(keyB.PublicKey)
	z.RecoveryForks = []params.ZBFTRecoveryFork{{Block: fork, Members: []params.ZBFTRecoveryMember{{Address: addrB, ConsensusKey: consB.PublicKey().Marshal()}}}}
	require.NoError(t, z.Check())

	memDB := rawdb.NewMemoryDatabase()
	newEngine := func(nodeKey *ecdsa.PrivateKey, consensusKey blst.SecretKey) *Backend {
		b := New(memDB, nil, nodeKey, consensusKey, &vm.Config{}, nil, new(cmn.TypeMux), tdmcore.NewMsgStore(), make(chan events.MessageEventer, 100), log.Root())
		require.NoError(t, b.SetConfig(z))
		return b
	}
	engineA, engineB := newEngine(sealKeys[indexA], termBLS[indexA]), newEngine(keyB, consB)
	engineA.SetPayout(z.Stakers[indexA].Address)
	engineB.SetPayout(z.Stakers[indexB].Address)
	genesis.MustCommit(memDB, triedb.NewDatabase(memDB, triedb.HashDefaults))
	chain, err := core.NewBlockChain(memDB, nil, genesis.Config, engineA, vm.Config{}, nil, nil, backends.NewInternalBackend(nil), log.Root())
	require.NoError(t, err)
	defer chain.Stop()
	require.NoError(t, engineA.Start(context.Background(), chain, chain.CurrentFullBlock, chain.HasBadBlock))
	require.NoError(t, engineB.Start(context.Background(), chain, chain.CurrentFullBlock, chain.HasBadBlock))

	// the committee of the config of the genesis has A only, and the epoch of the fork block has B
	before, err := chain.EpochByHeight(fork - 1)
	require.NoError(t, err)
	after, err := chain.EpochByHeight(fork)
	require.NoError(t, err)
	require.Equal(t, drawn, before.Committee.Members[0].Address)
	require.Equal(t, addrB, after.Committee.Members[0].Address)

	var blocks []*types.Block
	parent := chain.Genesis()
	for number := uint64(1); number <= fork+2; number++ {
		engine := engineA
		if number >= fork {
			engine = engineB
		}
		b, err := makeBlockWithoutSeal(chain, engine, parent)
		require.NoError(t, err)
		b, err = engine.AddSeal(b)
		require.NoError(t, err)
		parent = insertBlock(t, chain, engine, b)
		blocks = append(blocks, parent)
	}
	var headers []*types.Header
	for _, b := range blocks {
		headers = append(headers, b.Header())
	}

	// a node which has none of it: the chain is reset and the whole batch is verified at once
	require.NoError(t, chain.Reset())
	now = func() time.Time { return time.Unix(int64(headers[len(headers)-1].Time), 0) }
	defer func() { now = time.Now }()

	verify := func(batch []*types.Header) []error {
		_, results := engineA.VerifyHeaders(chain, batch, nil)
		var out []error
		for range batch {
			select {
			case err := <-results:
				out = append(out, err)
			case <-time.After(time.Minute):
				t.Fatal("timeout")
			}
		}
		return out
	}
	for i, err := range verify(headers) {
		require.NoError(t, err, "block %d of the batch which crosses the fork", headers[i].Number)
	}
	// the headers of the old committee alone
	for i, err := range verify(headers[:fork-1]) {
		require.NoError(t, err, "block %d before the fork", headers[i].Number)
	}
}
