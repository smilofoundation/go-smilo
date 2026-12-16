package backend

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

func stopTestState(t *testing.T) *state.StateDB {
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	return db
}

func forkMember(t *testing.T, i int) params.ZBFTRecoveryMember {
	bk, err := blst.RandKey()
	require.NoError(t, err)
	return params.ZBFTRecoveryMember{Address: common.BigToAddress(big.NewInt(int64(7000 + i))), ConsensusKey: bk.PublicKey().Marshal()}
}

// The end of a term of a stage B chain without a committee stops the chain with the error of the block (once in the log of the height),
// whatever the reason the committee cannot be drawn; inside a term, and on any other chain, the committee of the epoch before stays.
func TestNextCommitteeStopsAStageBChainAtTheEndOfATerm(t *testing.T) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, TermLength: 120, TermFreeze: 60, SeatSize: big.NewInt(1), MaxCommitteeSize: 4, StageB: &params.ZBFTStageB{}}
	cfg := &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: z}
	sp := staking.ParamsOf(cfg.ChainID, z)
	require.True(t, sp.StageB)
	sb := &Backend{zbft: z, logger: log.New()}
	current := &types.Committee{}
	db := stopTestState(t)
	staking.Init(db)

	// the last block of the term 0 (120): the term 1 is undecided (a state the config forbids)
	got, err := sb.nextCommittee(db, cfg, sp, 120, current)
	require.Nil(t, got)
	require.True(t, errors.Is(err, staking.ErrRotationUndecided), "%v", err)
	require.Equal(t, uint64(120), sb.stopLogged.Load(), "logged for the height")

	// refused at the close of the registration (no key registered): the chain stops
	var decidedAt uint64
	for h := uint64(1); h < 120 && decidedAt == 0; h++ {
		if _, decided, accepted := staking.DecideRotation(db, sp, h, 100); decided {
			require.False(t, accepted)
			decidedAt = h
		}
	}
	require.NotZero(t, decidedAt, "the rotation is decided before the end of the term")
	require.Equal(t, staking.RotationRefused, staking.RotationOf(db, 1))
	got, err = sb.nextCommittee(db, cfg, sp, 120, current)
	require.Nil(t, got)
	require.True(t, errors.Is(err, staking.ErrRotationRefused), "%v", err)

	// accepted, but the committee cannot be drawn (no seed here): any error at the end of a term stops the chain, not only the two
	// sentinels, or the keys of a term which is over would go on sealing
	db2 := stopTestState(t)
	staking.Init(db2)
	require.NoError(t, nameForkKeys(db2, sp, &params.ZBFTRecoveryFork{Block: 120, Members: []params.ZBFTRecoveryMember{forkMember(t, 0), forkMember(t, 1), forkMember(t, 2), forkMember(t, 3)},
		Keys: []params.ZBFTRecoveryMember{forkMember(t, 4), forkMember(t, 5), forkMember(t, 6), forkMember(t, 7), forkMember(t, 8)}}, 120))
	got, err = sb.nextCommittee(db2, cfg, sp, 120, current)
	require.Nil(t, got)
	require.Error(t, err)
	require.False(t, errors.Is(err, staking.ErrRotationRefused) || errors.Is(err, staking.ErrRotationUndecided), "%v", err)

	// inside a term the committee of the epoch before stays (the same error is a bad config of the draw, not the end of a term)
	got, err = sb.nextCommittee(db, cfg, sp, 59, current)
	require.NoError(t, err)
	require.Same(t, current, got)

	// a chain which is not stage B keeps it at the end of a term too
	za := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, TermLength: 120, TermFreeze: 60, SeatSize: big.NewInt(1)}
	cfgA := &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: za}
	spA := staking.ParamsOf(cfgA.ChainID, za)
	sbA := &Backend{zbft: za, logger: log.New()}
	got, err = sbA.nextCommittee(stopTestState(t), cfgA, spA, 120, current)
	require.NoError(t, err)
	require.Same(t, current, got)
}

// The keys a fork names are the members when it names none, and are the keys of the term of the first block after it.
func TestNameForkKeysNamesTheTermOfTheNextBlock(t *testing.T) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, TermLength: 120, TermFreeze: 60, SeatSize: big.NewInt(1), StageB: &params.ZBFTStageB{}}
	sp := staking.ParamsOf(big.NewInt(61), z)
	members := []params.ZBFTRecoveryMember{forkMember(t, 0), forkMember(t, 1), forkMember(t, 2), forkMember(t, 3)}
	keys := []params.ZBFTRecoveryMember{forkMember(t, 4), forkMember(t, 5), forkMember(t, 6), forkMember(t, 7)}

	db := stopTestState(t)
	staking.Init(db)
	// a fork at the end of the term 0 names the keys it lists, for the term 1
	require.NoError(t, nameForkKeys(db, sp, &params.ZBFTRecoveryFork{Block: 120, Members: members, Keys: keys}, 120))
	require.Equal(t, uint64(4), staking.NamedCount(db, 1))
	require.Equal(t, staking.RotationAccepted, staking.RotationOf(db, 1))
	for _, k := range keys {
		require.True(t, staking.IsNamed(db, k.Address, 1))
	}
	for _, m := range members {
		require.False(t, staking.IsNamed(db, m.Address, 1), "the members are keys of the term before")
	}

	// a fork inside a term which lists no keys names its members for the term of the block after it (the same term)
	db = stopTestState(t)
	staking.Init(db)
	require.NoError(t, nameForkKeys(db, sp, &params.ZBFTRecoveryFork{Block: 40, Members: members}, 40))
	require.Equal(t, uint64(4), staking.NamedCount(db, 0))
	require.True(t, staking.IsNamed(db, members[0].Address, 0))

	// a key which cannot be named (the same key twice) is an error: the block of the fork is invalid
	db = stopTestState(t)
	staking.Init(db)
	require.Error(t, nameForkKeys(db, sp, &params.ZBFTRecoveryFork{Block: 120, Members: members, Keys: []params.ZBFTRecoveryMember{keys[0], keys[0], keys[1], keys[2]}}, 120))
	require.Equal(t, uint64(0), staking.NamedCount(db, 1), "nothing is written")
}
