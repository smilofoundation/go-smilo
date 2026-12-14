package vm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

func oracleChain(t *testing.T, z *params.ZBFTConfig) (*state.StateDB, *params.ChainConfig) {
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	return db, &params.ChainConfig{ChainID: big.NewInt(1), ZBFT: z}
}

func oracleEVM(db *state.StateDB, cfg *params.ChainConfig, height uint64) *EVM {
	return NewEVM(BlockContext{BlockNumber: new(big.Int).SetUint64(height)}, TxContext{}, db, db, cfg, Config{})
}

func staticPrice(t *testing.T, db *state.StateDB, cfg *params.ChainConfig, symbol string) ([]byte, error) {
	evm := oracleEVM(db, cfg, 100)
	out, _, err := evm.StaticCall(common.Address{9}, params.ZBFTStakingAddress, append([]byte{StakingOpOracleRead, byte(len(symbol))}, symbol...), 1_000_000, false)
	return out, err
}

// Without an oracle in the config the operations 0x07 and 0x08 do not exist: a call reverts with its gas intact and writes nothing, and a
// static call returns what it always did (nothing: the account has no code).
func TestOracleOpsAreOffWithoutAnOracle(t *testing.T) {
	z := &params.ZBFTConfig{SeatSize: big.NewInt(1000), TermLength: 100, UnbondingPeriod: 300, EpochPeriod: 20}
	db, cfg := oracleChain(t, z)
	empty, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	want := empty.IntermediateRoot(true)
	for _, op := range []byte{StakingOpOracleVote, StakingOpOracleRead} {
		for _, input := range [][]byte{{op}, append([]byte{op}, make([]byte, 80)...)} {
			out, left, err := oracleEVM(db, cfg, 5).runZBFTStaking(common.Address{9}, input, 5_000_000, new(uint256.Int))
			require.Equal(t, ErrExecutionReverted, err)
			require.Equal(t, errStakingInput.Error(), string(out))
			require.Equal(t, uint64(5_000_000), left, "the gas is intact")
			require.Equal(t, want, db.IntermediateRoot(true), "nothing was written")
		}
	}
	out, err := staticPrice(t, db, cfg, "AAA-USD")
	require.NoError(t, err)
	require.Empty(t, out, "a static call to the account returns nothing, as before the oracle")
	require.Equal(t, want, db.IntermediateRoot(true))
}

type oracleVoter struct {
	addr common.Address
	key  []byte
	sk   blst.SecretKey
}

func oracleSetup(t *testing.T, n int, seats int64) (*state.StateDB, *params.ChainConfig, *staking.Params, []oracleVoter) {
	z := &params.ZBFTConfig{SeatSize: big.NewInt(1000), UnbondingPeriod: 300, EpochPeriod: 20,
		Oracle: &params.ZBFTOracleConfig{Symbols: []string{"AAA-USD", "BBB-USD"}, VotePeriod: 10}}
	require.NoError(t, z.Oracle.Check(z))
	db, cfg := oracleChain(t, z)
	p := staking.ParamsOf(cfg.ChainID, z)
	require.True(t, p.OracleOn())
	var vs []oracleVoter
	for i := 0; i < n; i++ {
		sk, err := blst.RandKey()
		require.NoError(t, err)
		a := common.Address{0xa0, byte(i + 1)}
		key := sk.PublicKey().Marshal()
		pop := sk.POPProof(staking.POPMessage(cfg.ChainID, a, key)).Marshal()
		require.NoError(t, staking.Bond(db, p, a, big.NewInt(seats*1000), key, pop))
		vs = append(vs, oracleVoter{addr: a, key: key, sk: sk})
	}
	return db, cfg, p, vs
}

func reports(vals ...int64) []staking.Report {
	out := make([]staking.Report, len(vals))
	for i, v := range vals {
		out[i] = staking.Report{Price: big.NewInt(v), Confidence: 100}
	}
	return out
}

func decodeWords(t *testing.T, out []byte) [4]*big.Int {
	require.Equal(t, 128, len(out))
	var w [4]*big.Int
	for i := range w {
		w[i] = new(big.Int).SetBytes(out[32*i : 32*(i+1)])
	}
	return w
}

func TestOracleOpsVoteAndReadWithAnOracle(t *testing.T) {
	db, cfg, p, vs := oracleSetup(t, 4, 3)
	salt := func(r, i int) common.Hash { return common.BigToHash(big.NewInt(int64(100*r + i))) }
	vote := func(i int, round uint64, reveal, next []staking.Report, revealSalt common.Hash) ([]byte, uint64, error) {
		commit := staking.OracleCommit(cfg.ChainID, vs[i].addr, salt(int(round), i), next)
		in := staking.EncodeOracleVote(StakingOpOracleVote, commit, revealSalt, reveal)
		return oracleEVM(db, cfg, (round-1)*10+1).runZBFTStaking(vs[i].addr, in, 1_000_000, new(uint256.Int))
	}
	// the price before any round
	out, left, err := oracleEVM(db, cfg, 5).runZBFTStaking(common.Address{9}, append([]byte{StakingOpOracleRead, 7}, "AAA-USD"...), 100_000, new(uint256.Int))
	require.NoError(t, err)
	require.Equal(t, uint64(100_000-stakingGasOracleRead), left)
	w := decodeWords(t, out)
	require.Equal(t, [4]int64{0, 0, 0, 0}, [4]int64{w[0].Int64(), w[1].Int64(), w[2].Int64(), w[3].Int64()})
	// the first round: four commits
	for i := range vs {
		_, left, err := vote(i, 1, nil, reports(100, 7), common.Hash{})
		require.NoError(t, err)
		require.Equal(t, uint64(1_000_000-stakingGasOracleVote), left, "a vote costs its gas")
	}
	// a second vote of the same round reverts, with the gas not used
	out, left, err = vote(0, 1, nil, reports(100, 7), common.Hash{})
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, staking.ErrOracleVoted.Error(), string(out))
	require.Equal(t, uint64(1_000_000-stakingGasOracleVote), left)
	staking.ProcessOracle(db, p, 10, 1000)
	// the second round: the reveals
	for i := range vs {
		_, _, err := vote(i, 2, reports(100, 7), reports(100, 7), salt(1, i))
		require.NoError(t, err)
	}
	staking.ProcessOracle(db, p, 20, 2000)

	// the call and the static call read the same price
	for _, symbol := range []string{"AAA-USD", "BBB-USD"} {
		in := append([]byte{StakingOpOracleRead, byte(len(symbol))}, symbol...)
		viaCall, _, err := oracleEVM(db, cfg, 25).runZBFTStaking(common.Address{9}, in, 100_000, new(uint256.Int))
		require.NoError(t, err)
		viaStatic, err := staticPrice(t, db, cfg, symbol)
		require.NoError(t, err)
		require.Equal(t, viaCall, viaStatic)
		w = decodeWords(t, viaCall)
		want := int64(100)
		if symbol == "BBB-USD" {
			want = 7
		}
		require.Equal(t, int64(2), w[0].Int64(), "the round")
		require.Equal(t, want, w[1].Int64(), "the price of %s", symbol)
		require.Equal(t, int64(2000), w[2].Int64(), "the time of the close")
		require.Equal(t, int64(1), w[3].Int64(), "success")
	}
	// an unknown symbol, a symbol with the wrong length byte, and a value reverts
	out, err = staticPrice(t, db, cfg, "NOPE")
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, staking.ErrOracleSymbol.Error(), string(out))
	_, _, err = oracleEVM(db, cfg, 25).runZBFTStaking(common.Address{9}, []byte{StakingOpOracleRead, 9, 'A'}, 100_000, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	_, _, err = oracleEVM(db, cfg, 25).runZBFTStaking(common.Address{9}, []byte{StakingOpOracleRead}, 100_000, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	// not enough gas
	_, left, err = oracleEVM(db, cfg, 25).runZBFTStaking(common.Address{9}, append([]byte{StakingOpOracleRead, 7}, "AAA-USD"...), stakingGasOracleRead-1, new(uint256.Int))
	require.Equal(t, ErrOutOfGas, err)
	require.Equal(t, uint64(0), left)
	_, left, err = vote(0, 3, nil, nil, common.Hash{})
	require.NoError(t, err)
	_, left, err = oracleEVM(db, cfg, 21).runZBFTStaking(vs[1].addr, staking.EncodeOracleVote(StakingOpOracleVote, common.Hash{}, common.Hash{}, nil), stakingGasOracleVote-1, new(uint256.Int))
	require.Equal(t, ErrOutOfGas, err)
}

func TestOracleVoteRefusesCoinGarbageAndANonStaker(t *testing.T) {
	db, cfg, _, vs := oracleSetup(t, 1, 3)
	evm := func() *EVM { return oracleEVM(db, cfg, 5) }
	in := staking.EncodeOracleVote(StakingOpOracleVote, common.Hash{1}, common.Hash{}, nil)
	out, left, err := evm().runZBFTStaking(vs[0].addr, in, 1_000_000, uint256.NewInt(1))
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, errStakingNoValue.Error(), string(out))
	require.Equal(t, uint64(1_000_000-stakingGasOracleVote), left)
	out, _, err = evm().runZBFTStaking(vs[0].addr, []byte{StakingOpOracleVote, 1, 2, 3}, 1_000_000, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, staking.ErrOracleInput.Error(), string(out))
	out, _, err = evm().runZBFTStaking(common.Address{0xee}, in, 1_000_000, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, staking.ErrOracleSeats.Error(), string(out))
}

// A read only frame may read a price, nothing else: a vote by a static call (and by a call inside a read only frame) changes nothing.
func TestOracleOnlyTheReadWorksInAReadOnlyFrame(t *testing.T) {
	db, cfg, _, vs := oracleSetup(t, 1, 3)
	before := db.IntermediateRoot(true)
	in := staking.EncodeOracleVote(StakingOpOracleVote, common.Hash{1}, common.Hash{}, nil)
	out, _, err := oracleEVM(db, cfg, 5).StaticCall(vs[0].addr, params.ZBFTStakingAddress, in, 1_000_000, false)
	require.NoError(t, err)
	require.Empty(t, out, "a vote in a static call does nothing, as every other operation")
	require.Equal(t, before, db.IntermediateRoot(true))
	// the read operation of a call in a read only frame is allowed, the vote is not
	evm := oracleEVM(db, cfg, 5)
	evm.readOnly = true
	_, _, err = evm.runZBFTStaking(vs[0].addr, in, 1_000_000, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	out, _, err = evm.runZBFTStaking(vs[0].addr, append([]byte{StakingOpOracleRead, 7}, "AAA-USD"...), 1_000_000, new(uint256.Int))
	require.NoError(t, err)
	require.Equal(t, 128, len(out))
	require.Equal(t, before, db.IntermediateRoot(true))
}

// The read takes no coin: it would stay in the account for nobody (as every operation without a use for coin).
func TestOracleReadRefusesCoin(t *testing.T) {
	db, cfg, _, _ := oracleSetup(t, 1, 3)
	before := db.IntermediateRoot(true)
	out, left, err := oracleEVM(db, cfg, 5).runZBFTStaking(common.Address{9}, append([]byte{StakingOpOracleRead, 7}, "AAA-USD"...), 100_000, uint256.NewInt(5))
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, errStakingNoValue.Error(), string(out))
	require.Equal(t, uint64(100_000), left, "the gas is intact: the check is before the read")
	require.Equal(t, before, db.IntermediateRoot(true))
}

// A STATICCALL from a contract of the private state (which has no account of the staking in it) reads the public oracle: public data.
func TestOracleStaticReadFromAPrivateCallerReadsThePublicPrice(t *testing.T) {
	db, cfg, _, _ := oracleSetup(t, 1, 3)
	out, err := staticPrice(t, db, cfg, "AAA-USD")
	require.NoError(t, err)
	require.Equal(t, 128, len(out))
}
