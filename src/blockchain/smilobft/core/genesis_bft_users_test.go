package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// bftUsersGenesis is the genesis of an Istanbul or SportDAO chain whose Autonity contract has the users.
func bftUsersGenesis(engine string, users []params.User) *Genesis {
	config := &params.ChainConfig{ChainID: big.NewInt(1337), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0),
		EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0)}
	if engine == "istanbul" {
		config.Istanbul = &params.IstanbulConfig{Epoch: 30000, BlockPeriod: 1, RequestTimeout: 10000}
	} else {
		config.SportDAO = &params.SportDAOConfig{Epoch: 30000}
	}
	config.AutonityContractConfig = &params.AutonityContractGenesis{Users: users}
	return &Genesis{Config: config, GasLimit: 30_000_000, Difficulty: big.NewInt(1), ExtraData: make([]byte, types.BFTExtraVanity)}
}

func user(address byte, kind params.UserType) params.User {
	a := common.Address{address}
	return params.User{Address: &a, Type: kind, Stake: 100}
}

func validatorsOf(t *testing.T, g *Genesis) []common.Address {
	t.Helper()
	extra, err := types.ExtractBFTExtra(g.GetExtraData())
	require.NoError(t, err)
	return extra.Validators
}

// Only the users of type validator are validators of the genesis: a stake holder or a participant runs no validator, and the chain
// would wait for its votes (#304). The order is the one of the users.
func TestGenesisValidatorsAreTheUsersOfTypeValidator(t *testing.T) {
	for _, engine := range []string{"istanbul", "sportdao"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			// not in the order of the addresses: the validators come in the order of the users
			users := []params.User{
				user(3, params.UserValidator), user(2, params.UserStakeHolder), user(1, params.UserValidator),
				user(4, params.UserParticipant), user(5, ""), user(6, "Validator"),
			}
			g := bftUsersGenesis(engine, users)
			require.NoError(t, g.SetBFT())
			require.Equal(t, []common.Address{{3}, {1}}, validatorsOf(t, g))

			// the block which Commit stores has the same validators
			db := rawdb.NewMemoryDatabase()
			block, err := bftUsersGenesis(engine, users).Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
			require.NoError(t, err)
			extra, err := types.ExtractBFTHeaderExtra(block.Header())
			require.NoError(t, err)
			require.Equal(t, []common.Address{{3}, {1}}, extra.Validators)
		})
	}
}

// A genesis whose users are all validators has the extra data it had (so the hash it had, the hash is a function of it and
// TestGenesisHashChangesWithTheValidatorsOnly shows it moves with it): the hash of a chain which names no other user does not change.
func TestGenesisOfValidatorUsersKeepsItsExtraData(t *testing.T) {
	for _, engine := range []string{"istanbul", "sportdao"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			users := []params.User{user(1, params.UserValidator), user(2, params.UserValidator), user(3, params.UserValidator)}
			g := bftUsersGenesis(engine, users)
			// what SetBFT did before: every user
			old, err := types.PrepareExtra(g.GetExtraData(), []common.Address{{1}, {2}, {3}})
			require.NoError(t, err)
			require.NoError(t, g.SetBFT())
			require.Equal(t, old, g.GetExtraData())
			// and it is the same when SetBFT runs twice
			require.NoError(t, g.SetBFT())
			require.Equal(t, old, g.GetExtraData())
		})
	}
}

// A user of another type changes the hash of the genesis: the extra data lists the validators only.
func TestGenesisHashChangesWithTheValidatorsOnly(t *testing.T) {
	hash := func(users []params.User) common.Hash {
		db := rawdb.NewMemoryDatabase()
		block, err := bftUsersGenesis("istanbul", users).Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		require.NoError(t, err)
		return block.Hash()
	}
	v1, v2 := user(1, params.UserValidator), user(2, params.UserValidator)
	require.Equal(t, hash([]params.User{v1, v2}), hash([]params.User{v1, v2, user(9, params.UserStakeHolder)}), "a stake holder is no validator")
	require.Equal(t, hash([]params.User{v1, v2}), hash([]params.User{v1, user(9, params.UserParticipant), v2}))
	require.NotEqual(t, hash([]params.User{v1, v2}), hash([]params.User{v1, user(9, params.UserValidator), v2}))
}

// Users and not one of them a validator: the genesis is refused (before, the stake holders became the validators); no users: the
// extra data of the file stays.
func TestGenesisWithoutAValidatorUser(t *testing.T) {
	for _, engine := range []string{"istanbul", "sportdao"} {
		g := bftUsersGenesis(engine, []params.User{user(1, params.UserStakeHolder), user(2, params.UserParticipant)})
		require.Error(t, g.SetBFT(), engine)
		db := rawdb.NewMemoryDatabase()
		_, err := bftUsersGenesis(engine, []params.User{user(1, params.UserStakeHolder)}).Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		require.Error(t, err, engine)
		// a type of another case is no validator either
		require.Error(t, bftUsersGenesis(engine, []params.User{user(1, "Validator")}).SetBFT(), engine)
	}

	g := bftUsersGenesis("istanbul", nil)
	file := []byte{1, 2, 3}
	g.SetExtraData(file)
	require.NoError(t, g.SetBFT())
	require.Equal(t, file, g.GetExtraData())
}

// A user of type validator without an address is a config which was not prepared: an error, not a panic.
func TestGenesisValidatorUserWithoutAnAddress(t *testing.T) {
	g := bftUsersGenesis("istanbul", []params.User{{Type: params.UserValidator, Enode: "enode://x"}})
	require.Error(t, g.SetBFT())
}

// The genesis of the node, written by Commit with the validators of the users and read again from the same file at the next start
// (SetupGenesisBlock compares ToBlock(nil), which does not run SetBFT, with the stored hash): the file whose extra data lists the
// validators matches; a file which lists none (the vanity only) does not, for the users of either kind.
func TestGenesisRestartWithTheUsersOfAnotherType(t *testing.T) {
	validators := []common.Address{{1}, {2}}
	users := []params.User{user(1, params.UserValidator), user(9, params.UserStakeHolder), user(2, params.UserValidator)}
	file := func() *Genesis {
		g := bftUsersGenesis("istanbul", users)
		extra, err := types.PrepareExtra(g.GetExtraData(), validators)
		require.NoError(t, err)
		g.SetExtraData(extra)
		return g
	}
	db := rawdb.NewMemoryDatabase()
	_, stored, err := SetupGenesisBlock(db, triedb.NewDatabase(db, triedb.HashDefaults), file())
	require.NoError(t, err)
	_, again, err := SetupGenesisBlock(db, triedb.NewDatabase(db, triedb.HashDefaults), file())
	require.NoError(t, err, "the same genesis file at the next start")
	require.Equal(t, stored, again)
}
