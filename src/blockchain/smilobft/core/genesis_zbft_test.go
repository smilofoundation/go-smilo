package core

import (
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

func zbftTestConfig(t *testing.T, n int) *params.ZBFTConfig {
	cfg := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50, SeatSize: big.NewInt(1000), UnbondingPeriod: 20}
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		addr := crypto.PubkeyToAddress(nk.PublicKey)
		key := bk.PublicKey().Marshal()
		cfg.Stakers = append(cfg.Stakers, params.ZBFTStaker{
			Address: addr, Seats: uint64(i + 1), ConsensusKey: key,
			POP: bk.POPProof(staking.POPMessage(big.NewInt(61), addr, key)).Marshal(),
		})
	}
	return cfg
}

func zbftTestChainConfig(cfg *params.ZBFTConfig) *params.ChainConfig {
	return &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: cfg}
}

// The genesis of a ZBFT chain has the ZBFT digest, difficulty 1 and the committee of the stakers in its epoch (a vote for each
// seat, in the order of the staking), the stake in the state of the staking account, and no contract.
func TestZBFTGenesis(t *testing.T) {
	cfg := zbftTestConfig(t, 4) // seats 1, 2, 3, 4
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000, Alloc: types.GenesisAlloc{common.HexToAddress("0x1"): {Balance: big.NewInt(7)}}}
	block := g.ToBlock(nil)
	h := block.Header()
	require.Equal(t, types.ZBFTDigest, h.MixDigest)
	require.Equal(t, int64(1), h.Difficulty.Int64())
	require.NotNil(t, h.Epoch)
	require.Equal(t, 4, h.Epoch.Committee.Len())
	require.Equal(t, uint64(0), h.Epoch.PreviousEpochBlock.Uint64())
	require.Equal(t, uint64(50), h.Epoch.NextEpochBlock.Uint64())
	require.Equal(t, int64(10), h.Epoch.Committee.TotalVotingPower().Int64(), "1+2+3+4 seats")
	// the order of the staking: most seats first
	for i, m := range h.Epoch.Committee.Members {
		require.Equal(t, uint64(i), m.Index)
		require.NotNil(t, m.ConsensusKey)
		require.Equal(t, int64(4-i), m.VotingPower.Int64())
		require.Equal(t, cfg.Stakers[3-i].Address, m.Address)
	}
	require.Equal(t, int64(7), h.Epoch.Committee.Quorum().Int64(), "ceil(2*10/3)")
	// the same config makes the same block, and the header survives RLP
	require.Equal(t, block.Hash(), g.ToBlock(nil).Hash())
	enc, err := rlp.EncodeToBytes(h)
	require.NoError(t, err)
	var dec types.Header
	require.NoError(t, rlp.DecodeBytes(enc, &dec))
	require.Equal(t, h.Hash(), dec.Hash())
	require.True(t, dec.Epoch.Equal(h.Epoch))
}

// The stake is in the state: the staking account has the coin of the seats of the stakers and a nonce.
func TestZBFTGenesisStakeIsInTheState(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	tdb := triedb.NewDatabase(db, triedb.HashDefaults)
	block, err := g.Commit(db, tdb)
	require.NoError(t, err)
	st, err := state.New(block.Root(), state.NewDatabase(tdb, nil))
	require.NoError(t, err)
	require.Equal(t, int64(10*1000), st.GetBalance(staking.Address).ToBig().Int64(), "10 seats of 1000")
	require.Equal(t, uint64(1), st.GetNonce(staking.Address), "the account is not empty for the clearing of empty accounts")
	require.Equal(t, uint64(4), staking.Seats(st, cfg.Stakers[3].Address))
	require.Equal(t, int64(10*1000), staking.ReadTotals(st).Bonded.Int64())
	for _, s := range cfg.Stakers {
		require.Equal(t, []byte(s.ConsensusKey), staking.KeyOf(st, s.Address))
	}
}

// Commit writes the epoch header and the contracts config of the genesis for the node.
func TestZBFTGenesisCommit(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	tdb := triedb.NewDatabase(db, nil)
	block, err := g.Commit(db, tdb)
	require.NoError(t, err)
	cc, _ := rawdb.ReadContractsConfig(db, 0)
	require.NotNil(t, cc)
	require.Equal(t, uint64(50), cc.EpochPeriod.Uint64())
	require.Equal(t, uint64(1), cc.BlockPeriod.Uint64())
	require.Equal(t, uint64(30_000_000), cc.GasLimit.Uint64())
	require.Equal(t, uint64(1024), cc.Eip1559.GasLimitBoundDivisor.Uint64())
	require.Equal(t, block.Hash(), rawdb.ReadEpochHeaderHash(db))
}

// A genesis which is not valid is refused when the block is made.
func TestZBFTGenesisRefusals(t *testing.T) {
	good := zbftTestConfig(t, 4)
	clone := func() *params.ZBFTConfig {
		c := *good
		c.Stakers = append([]params.ZBFTStaker(nil), good.Stakers...)
		for i := range c.Stakers {
			c.Stakers[i].ConsensusKey = append([]byte(nil), good.Stakers[i].ConsensusKey...)
			c.Stakers[i].POP = append([]byte(nil), good.Stakers[i].POP...)
		}
		return &c
	}
	for name, mut := range map[string]func(*params.ZBFTConfig){
		"three stakers":    func(c *params.ZBFTConfig) { c.Stakers = c.Stakers[:3] },
		"no seat size":     func(c *params.ZBFTConfig) { c.SeatSize = nil },
		"zero address":     func(c *params.ZBFTConfig) { c.Stakers[1].Address = common.Address{} },
		"twice":            func(c *params.ZBFTConfig) { c.Stakers[1].Address = c.Stakers[0].Address },
		"no seats":         func(c *params.ZBFTConfig) { c.Stakers[1].Seats = 0 },
		"short key":        func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = c.Stakers[1].ConsensusKey[:40] },
		"same key":         func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = c.Stakers[0].ConsensusKey },
		"not a bls point":  func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = make([]byte, 48) },
		"proof of another": func(c *params.ZBFTConfig) { c.Stakers[1].POP = c.Stakers[0].POP },
		"no proof":         func(c *params.ZBFTConfig) { c.Stakers[1].POP = make([]byte, 96) },
	} {
		cfg := clone()
		mut(cfg)
		g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
		_, err := g.toBlock(nil, nil)
		require.Error(t, err, name)
	}
	// the chain config: refunded gas leaves no tip to pay, and a Tendermint contract does not go with it
	for name, cc := range map[string]*params.ChainConfig{
		"refunded gas": {ChainID: big.NewInt(61), IsGasRefunded: true, ZBFT: good},
		"tendermint":   {ChainID: big.NewInt(61), Tendermint: &params.TendermintConfig{}, ZBFT: good},
	} {
		_, err := (&Genesis{Config: cc, GasLimit: 30_000_000}).toBlock(nil, nil)
		require.Error(t, err, name)
	}
	// the alloc must not give coin to the staking account
	g2 := &Genesis{Config: zbftTestChainConfig(good), GasLimit: 30_000_000, Alloc: types.GenesisAlloc{staking.Address: {Balance: big.NewInt(1)}}}
	_, err := g2.toBlock(nil, nil)
	require.Error(t, err)
}

// The transport of the consensus messages is the engine channel, the only one: the key may be left out or be "engine"; any other value
// (the removed "acn" among them) is refused, and the genesis keeps no enode of a staker.
func TestZBFTTransport(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	for _, transport := range []string{"", "engine"} {
		cfg.Transport = transport
		require.NoError(t, cfg.Check(), transport)
		g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
		require.NotPanics(t, func() { g.ToBlock(nil) }, transport)
	}
	for _, transport := range []string{"acn", "udp"} {
		cfg.Transport = transport
		require.Error(t, cfg.Check(), transport)
	}
}

// zbftTermConfig is a config with terms: n stakers with one seat each, each with one term key (a seal key and its own BLS key).
func zbftTermConfig(t *testing.T, n int, maxCommittee uint64) (*params.ZBFTConfig, []common.Address, map[common.Address]blst.SecretKey) {
	cfg := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50, SeatSize: big.NewInt(1000), UnbondingPeriod: 20, Transport: "engine",
		TermLength: 500, TermFreeze: 100, MaxCommitteeSize: maxCommittee}
	var seals []common.Address
	secrets := map[common.Address]blst.SecretKey{}
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		addr := crypto.PubkeyToAddress(nk.PublicKey)
		key := bk.PublicKey().Marshal()
		// the staker's own key and a term key: another seal key, another BLS key
		seal, err := crypto.GenerateKey()
		require.NoError(t, err)
		tbk, err := blst.RandKey()
		require.NoError(t, err)
		sealAddr := crypto.PubkeyToAddress(seal.PublicKey)
		tk := tbk.PublicKey().Marshal()
		msg := staking.TermKeyMessage(big.NewInt(61), 0, addr, sealAddr, tk)
		sig, err := crypto.Sign(crypto.Keccak256(msg), seal)
		require.NoError(t, err)
		cfg.Stakers = append(cfg.Stakers, params.ZBFTStaker{
			Address: addr, Seats: 1, ConsensusKey: key, POP: bk.POPProof(staking.POPMessage(big.NewInt(61), addr, key)).Marshal(),
			TermKeys: []params.ZBFTTermKey{{Seal: sealAddr, BLS: tk, POP: tbk.POPProof(msg).Marshal(), SealSig: sig}},
		})
		seals = append(seals, sealAddr)
		secrets[sealAddr] = tbk
	}
	return cfg, seals, secrets
}

// With terms the committee is made of the term keys, one vote each, drawn from the keys of the term by the seed of the epoch: the genesis
// epoch has the committee of the epoch 0, and the next epochs, whose seeds are made at the end of each epoch, others.
func TestZBFTCommitteeIsDrawnFromTheTerm(t *testing.T) {
	cfg, seals, _ := zbftTermConfig(t, 12, 5)
	require.NoError(t, cfg.Check())
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	block := g.ToBlock(nil)
	committee := block.Header().Epoch.Committee
	require.Equal(t, 5, committee.Len(), "the committee has the size of the config, of the 12 keys")
	inSeals := map[common.Address]bool{}
	for _, s := range seals {
		inSeals[s] = true
	}
	for _, m := range committee.Members {
		require.True(t, inSeals[m.Address], "a member is a term key, not a staker")
		require.Equal(t, int64(1), m.VotingPower.Int64(), "one vote each")
	}
	// the committee of the next epochs from the state of the genesis: another seed for each epoch, so other committees
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	require.NoError(t, g.initZBFTStaking(db))
	chainCfg := zbftTestChainConfig(cfg)
	p := ZBFTStakingParams(chainCfg)
	seen := map[string]bool{}
	for epoch := uint64(0); epoch < 6; epoch++ {
		if epoch >= 2 {
			staking.AdvanceSeed(db, epoch-2) // the end of the epoch epoch-2 makes the seed of the epoch epoch
		}
		c, err := ZBFTCommitteeOf(db, chainCfg, p.EpochPeriod*epoch+1)
		require.NoError(t, err)
		var ids string
		for _, m := range c.Members {
			ids += m.Address.Hex()
		}
		seen[ids] = true
		// the same epoch gives the same committee (the draw is a function of the state)
		again, err := ZBFTCommitteeOf(db, chainCfg, p.EpochPeriod*epoch+2)
		require.NoError(t, err)
		require.Equal(t, c.Members, again.Members)
	}
	require.Greater(t, len(seen), 3, "the committees of the epochs differ")
	// the seeds are made once: advancing the same epoch again changes nothing
	s2, ok := staking.SeedOf(db, 4)
	require.True(t, ok)
	staking.AdvanceSeed(db, 2)
	s2b, _ := staking.SeedOf(db, 4)
	require.Equal(t, s2, s2b)
	// no seed for an epoch which the chain has not reached
	_, ok = staking.SeedOf(db, 50)
	require.False(t, ok)
}

// A key which was proved guilty of an equivocation, and the keys of a jailed staker, are not in the committee of the next epochs, and the
// penalty is the debt of the staker.
func TestZBFTCommitteeExcludesTheGuilty(t *testing.T) {
	cfg, _, secrets := zbftTermConfig(t, 12, 12)
	require.NoError(t, cfg.Check())
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	require.NoError(t, g.initZBFTStaking(db))
	chainCfg := zbftTestChainConfig(cfg)
	p := ZBFTStakingParams(chainCfg)

	before, err := ZBFTCommitteeOf(db, chainCfg, 2)
	require.NoError(t, err)
	require.Equal(t, 12, before.Len())
	victim := before.Members[3].Address
	key, ok := staking.SealOwner(db, victim)
	require.True(t, ok)
	bk := secrets[victim]
	sign := func(code uint8, value common.Hash) staking.Statement {
		in := message.VoteSignatureInput(5, 1, code, value)
		return staking.Statement{Code: code, Height: 5, Round: 1, Value: value, Sig: bk.Sign(in[:]).Marshal()}
	}
	ev := &staking.Equivocation{Seal: victim, A: sign(message.PrevoteCode, common.Hash{1}), B: sign(message.PrevoteCode, common.Hash{2})}
	_, err = staking.ReportEquivocation(db, p, common.Address{0xee}, ev, 10)
	require.NoError(t, err)

	after, err := ZBFTCommitteeOf(db, chainCfg, 2)
	require.NoError(t, err)
	require.Equal(t, 11, after.Len(), "the guilty key is out")
	require.Nil(t, after.MemberByAddress(victim))
	// the staker is jailed too: its other keys (none here) and the next terms. The keys of other stakers stay.
	require.True(t, staking.Jailed(db, key.Staker, 0))
	for _, m := range after.Members {
		require.NotEqual(t, victim, m.Address)
	}
}

// A recovery fork replaces the committee from its block to the end of the epoch which holds it, in the lookup of the epoch of a height:
// the blocks before it and the epochs after it have the committee of the chain.
func TestZBFTRecoveryForkChangesTheCommitteeOfItsEpoch(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal, err := crypto.GenerateKey()
	require.NoError(t, err)
	member := crypto.PubkeyToAddress(seal.PublicKey)

	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	block, err := g.Commit(db, triedb.NewDatabase(db, nil))
	require.NoError(t, err)
	// the fork is in the config of the node after the genesis (the check of the config needs terms, the lookup does not)
	cfg.RecoveryForks = []params.ZBFTRecoveryFork{{Block: 20, Members: []params.ZBFTRecoveryMember{{Address: member, ConsensusKey: bk.PublicKey().Marshal()}}}}
	hc, err := NewHeaderChain(db, g.Config, ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	hc.SetCurrentHeadEpochHeader(block.Header())

	committeeAt := func(h uint64) int {
		info, err := hc.EpochByHeight(h)
		require.NoError(t, err)
		return len(info.Epoch.Committee.Members)
	}
	require.Equal(t, 4, committeeAt(1))
	require.Equal(t, 4, committeeAt(19))
	require.Equal(t, 1, committeeAt(20), "the fork block")
	require.Equal(t, 1, committeeAt(35))
	require.Equal(t, 1, committeeAt(50), "the end of the epoch")
	info, err := hc.EpochByHeight(30)
	require.NoError(t, err)
	require.Equal(t, member, info.Epoch.Committee.Members[0].Address)
	require.Equal(t, int64(1), info.Epoch.Committee.Members[0].VotingPower.Int64())
	require.Equal(t, uint64(50), info.Epoch.NextEpochBlock.Uint64(), "the epoch keeps its boundaries")

	// a fork which lists a key which is not a BLS key fails the lookup, it does not make a committee
	cfg.RecoveryForks[0].Members[0].ConsensusKey = []byte{1, 2, 3}
	_, err = hc.EpochByHeight(30)
	require.Error(t, err)
	require.Equal(t, 4, committeeAt(19), "the blocks before the fork do not read the fork")
}

// ZBFTRecoveryEpoch gives the committee of the fork to the epoch which holds the fork block and to no other, and never changes the epoch
// it is given (the epochs are cached and shared).
func TestZBFTRecoveryEpochDoesNotTouchItsInput(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal, err := crypto.GenerateKey()
	require.NoError(t, err)
	chain := zbftTestChainConfig(cfg)
	member := params.ZBFTRecoveryMember{Address: crypto.PubkeyToAddress(seal.PublicKey), ConsensusKey: bk.PublicKey().Marshal()}
	cfg.RecoveryForks = []params.ZBFTRecoveryFork{{Block: 20, Members: []params.ZBFTRecoveryMember{member}}}

	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(&params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50, SeatSize: big.NewInt(1000), UnbondingPeriod: 20, Stakers: cfg.Stakers}), GasLimit: 30_000_000}
	block, err := g.Commit(db, triedb.NewDatabase(db, nil))
	require.NoError(t, err)
	in := &types.EpochInfo{Epoch: *block.Header().Epoch.Copy(), EpochBlock: big.NewInt(0)}
	before := len(in.Committee.Members)

	out, err := ZBFTRecoveryEpoch(chain, in, 30)
	require.NoError(t, err)
	require.Len(t, out.Committee.Members, 1)
	require.Len(t, in.Committee.Members, before, "the epoch it was given is the same")
	require.NotSame(t, in, out)

	same, err := ZBFTRecoveryEpoch(chain, in, 19)
	require.NoError(t, err)
	require.Same(t, in, same, "no fork holds the height")
	later := &types.EpochInfo{Epoch: *block.Header().Epoch.Copy(), EpochBlock: big.NewInt(50)}
	same, err = ZBFTRecoveryEpoch(chain, later, 60)
	require.NoError(t, err)
	require.Same(t, later, same, "the epoch after the fork is the chain's")
	nilCfg, err := ZBFTRecoveryEpoch(nil, in, 30)
	require.NoError(t, err)
	require.Same(t, in, nilCfg)
}

// The committee of a recovery fork is built once (the keys are decoded once) and each call gets a copy: a caller which changes it does not
// change the next one, and a fork with other members has another committee.
func TestZBFTRecoveryCommitteeIsCachedAndCopied(t *testing.T) {
	member := func() params.ZBFTRecoveryMember {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		return params.ZBFTRecoveryMember{Address: crypto.PubkeyToAddress(nk.PublicKey), ConsensusKey: bk.PublicKey().Marshal()}
	}
	f := &params.ZBFTRecoveryFork{Block: 10, Members: []params.ZBFTRecoveryMember{member()}}
	a, err := ZBFTRecoveryCommittee(f)
	require.NoError(t, err)
	b, err := ZBFTRecoveryCommittee(f)
	require.NoError(t, err)
	require.NotSame(t, a, b)
	require.True(t, a.Equal(b))
	want := b.Copy()
	for _, changed := range []*types.Committee{a, b} { // the first call builds, the second one is served from the cache
		changed.Members[0].VotingPower.SetInt64(99)
		changed.Members[0].ConsensusKeyBytes[0] ^= 0xff
	}
	c, err := ZBFTRecoveryCommittee(f)
	require.NoError(t, err)
	require.Equal(t, int64(1), c.Members[0].VotingPower.Int64(), "a change of a copy does not reach the next call")
	require.True(t, c.Equal(want))
	// changed in place: another committee
	f.Members[0] = member()
	d, err := ZBFTRecoveryCommittee(f)
	require.NoError(t, err)
	require.False(t, d.Equal(c))
	require.Equal(t, f.Members[0].Address, d.Members[0].Address)
}

// A node which has blocks takes a new genesis file (geth init) only when it is a recovery fork above its head: a change of the parameters,
// or of a fork the chain has already reached, is refused (the second with the block to rewind to).
func TestZBFTSetupGenesisOfAChainWithBlocks(t *testing.T) {
	cfg, _, _ := zbftTermConfig(t, 4, 4)
	newGenesis := func(forks ...params.ZBFTRecoveryFork) *Genesis {
		c := *cfg
		c.RecoveryForks = forks
		return &Genesis{Config: zbftTestChainConfig(&c), GasLimit: 30_000_000}
	}
	db := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(db, triedb.HashDefaults)
	_, _, err := SetupGenesisBlock(db, tdb, newGenesis())
	require.NoError(t, err)
	head := &types.Header{Number: big.NewInt(5), Difficulty: big.NewInt(1)}
	rawdb.WriteHeader(db, head)
	rawdb.WriteHeadHeaderHash(db, head.Hash())

	member := params.ZBFTRecoveryMember{Address: common.Address{1}, ConsensusKey: cfg.Stakers[0].ConsensusKey}
	// a fork above the head: taken
	_, _, err = SetupGenesisBlock(db, tdb, newGenesis(params.ZBFTRecoveryFork{Block: 6, Members: []params.ZBFTRecoveryMember{member}}))
	require.NoError(t, err)
	// the same file again: taken
	_, _, err = SetupGenesisBlock(db, tdb, newGenesis(params.ZBFTRecoveryFork{Block: 6, Members: []params.ZBFTRecoveryMember{member}}))
	require.NoError(t, err)
	// moved to a block the head has reached: refused, rewind to the block before it
	_, _, err = SetupGenesisBlock(db, tdb, newGenesis(params.ZBFTRecoveryFork{Block: 4, Members: []params.ZBFTRecoveryMember{member}}))
	compat, ok := err.(*params.ConfigCompatError)
	require.True(t, ok, "got %v", err)
	require.Equal(t, uint64(3), compat.RewindToBlock)
	// a change of a parameter: refused
	changed := newGenesis(params.ZBFTRecoveryFork{Block: 6, Members: []params.ZBFTRecoveryMember{member}})
	changed.Config.ZBFT.Lottery = true
	_, _, err = SetupGenesisBlock(db, tdb, changed)
	require.Error(t, err)
	require.Contains(t, err.Error(), "can not change")
}

// A chain which enforces the rules (slash-rule-bps) keeps the hash of the committee of the first epoch in its state from the genesis; a chain
// which does not has the state it always had.
func TestZBFTGenesisRecordsTheCommitteeForTheRules(t *testing.T) {
	root := func(rulesOn bool) (common.Hash, *state.StateDB, *types.Block) {
		cfg, _, _ := zbftTermConfig(t, 4, 0)
		if rulesOn {
			cfg.SlashRuleBps, cfg.InnocenceWindow, cfg.AccountabilityRange, cfg.AccountabilityDelta = 2000, 10, 128, 5
		}
		db := rawdb.NewMemoryDatabase()
		g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
		tdb := triedb.NewDatabase(db, triedb.HashDefaults)
		block, err := g.Commit(db, tdb)
		require.NoError(t, err)
		st, err := state.New(block.Root(), state.NewDatabase(tdb, nil))
		require.NoError(t, err)
		return block.Root(), st, block
	}
	_, off, _ := root(false)
	_, ok := staking.CommitteeHash(off, 0)
	require.False(t, ok, "the rules are off: no record")

	_, on, block := root(true)
	h, ok := staking.CommitteeHash(on, 0)
	require.True(t, ok)
	var seals []byte
	for _, m := range block.Header().Epoch.Committee.Members {
		seals = append(seals, m.Address.Bytes()...)
	}
	require.Equal(t, crypto.Keccak256Hash(seals), h, "the hash of the ordered seals of the genesis committee")
}
