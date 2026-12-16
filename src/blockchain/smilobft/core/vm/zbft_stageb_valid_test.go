package vm

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/tracing"
)

// unshieldOp is an unshield of 1 wei to `to` from a note the fake verifier accepts: the root is the sealed root of the genesis.
func (c *stageBChain) unshieldOp(nullifier uint64) []byte {
	l, err := ledger.New(c.db, c.p, nil)
	require.NoError(c.t, err)
	l.SealRoots()
	root := l.Root()
	to := common.HexToAddress("0xcafe")
	in := append([]byte{StageBOpUnshield}, el(nullifier)...)
	in = append(in, el(nullifier+5000)...)
	in = append(in, root[:]...)
	in = append(in, common.BigToHash(big.NewInt(1)).Bytes()...)
	in = append(in, to[:]...)
	return append(in, proofBytes()...)
}

// Whatever makes an anonymous operation fail, called by a transaction (depth 0), makes the transaction invalid: ErrAnonInvalid, and the
// causes which do not depend on the state are ErrAnonMalformed as well. Called from a contract it only reverts. A deposit stays a revert.
func TestStageBAnonymousOperationFailureIsAnInvalidTransaction(t *testing.T) {
	c := stageBSetup(t)
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	good := c.unshieldOp(10)

	// state independent: the coin, the gas, the shape
	_, _, err := c.evm(10, user, 1).Call(user, staking.Address, good, 3_000_000, uint256.NewInt(1), false)
	requireIs(t, err, ErrAnonInvalid)
	requireIs(t, err, ErrAnonMalformed)
	_, _, err = c.evm(10, user, 1).Call(user, staking.Address, good, stageBGasUnshield-1, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonGas)
	requireIs(t, err, ErrAnonMalformed)
	_, _, err = c.evm(10, user, 1).Call(user, staking.Address, good[:len(good)-1], 3_000_000, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonMalformed)

	// state dependent: a proof which does not verify, a spent nullifier
	c.fake.fail = errors.New("no")
	_, _, err = c.evm(10, user, 1).Call(user, staking.Address, good, 3_000_000, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonInvalid)
	require.False(t, errors.Is(err, ErrAnonMalformed), "a refused proof depends on the state: the peer is not to blame")
	c.fake.fail = nil
	_, _, err = c.evm(10, user, 1).Call(user, staking.Address, good, 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = c.evm(11, user, 2).Call(user, staking.Address, good, 3_000_000, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonInvalid)
	require.False(t, errors.Is(err, ErrAnonMalformed))

	// a contract which calls the operation (depth 1) only gets a revert, and no lane is taken
	evm := c.evm(12, user, 3)
	evm.depth = 1
	out, _, err := evm.Call(user, staking.Address, c.unshieldOp(11), 3_000_000, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), errAnonDepth.Error())
	require.Zero(t, staking.LaneUsed(c.db, staking.LaneOther, 12))

	// a deposit which fails is still a revert
	_, _, err = c.evm(12, user, 3).Call(user, staking.Address, depositInput(1), 3_000_000, uint256.NewInt(1), false)
	require.Equal(t, ErrExecutionReverted, err)
}

// The lanes: a block holds `anon-other-per-block` exits, bonds and unshields; the next operation is invalid, a place is taken only by an
// operation which succeeded, the next block starts again, and a simulation neither checks nor takes a place.
func TestStageBLanes(t *testing.T) {
	c := stageBSetup(t)
	c.cfg.ZBFT.StageB.AnonOther = 2
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	call := func(height, nonce, nf uint64) error {
		_, _, err := c.evm(height, user, nonce).Call(user, staking.Address, c.unshieldOp(nf), 3_000_000, uint256.NewInt(0), false)
		return err
	}
	require.NoError(t, call(10, 1, 10))
	// a failed operation takes no place
	c.fake.fail = errors.New("no")
	requireIs(t, call(10, 2, 11), ErrAnonInvalid)
	c.fake.fail = nil
	require.Equal(t, uint64(1), staking.LaneUsed(c.db, staking.LaneOther, 10))
	require.NoError(t, call(10, 2, 11))
	proofs := len(c.fake.calls)
	err := call(10, 3, 12)
	require.Equal(t, proofs, len(c.fake.calls), "a full lane is found before the proof is verified")
	requireIs(t, err, ErrAnonInvalid)
	require.True(t, errors.Is(err, staking.ErrLaneFull), "%v", err)
	require.False(t, errors.Is(err, ErrAnonMalformed), "a full lane depends on the state")
	require.Equal(t, uint64(2), staking.LaneUsed(c.db, staking.LaneOther, 10))
	require.Zero(t, staking.LaneUsed(c.db, staking.LaneRegister, 10), "the lanes are apart")
	// the block 11 has its own count
	require.NoError(t, call(11, 3, 12))
	require.Equal(t, uint64(1), staking.LaneUsed(c.db, staking.LaneOther, 11))
	require.Zero(t, staking.LaneUsed(c.db, staking.LaneOther, 10), "a count of another height is read as 0")

	// a simulation (eth_call, estimateGas) at the height of a full block neither checks nor takes the lane
	require.NoError(t, call(11, 4, 13))
	sim := c.evm(11, user, 5)
	sim.TxContext.Simulated = true
	_, _, err = sim.Call(user, staking.Address, c.unshieldOp(14), 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	require.Equal(t, uint64(2), staking.LaneUsed(c.db, staking.LaneOther, 11), "a simulation takes no place")
	requireIs(t, call(11, 6, 15), ErrAnonInvalid)
}

// CheckStageBTx is what the pool asks: valid or not now, with the state as it was after the check (the same root).
func TestCheckStageBTx(t *testing.T) {
	c := stageBSetup(t)
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	good := c.unshieldOp(10)
	before := c.root()
	check := func(data []byte, value *big.Int, gas, height uint64) error {
		err := CheckStageBTx(c.db, c.cfg, user, data, value, gas, height)
		require.Equal(t, before, c.root(), "the check leaves the state as it was")
		return err
	}
	require.NoError(t, check(good, big.NewInt(0), 3_000_000, 10))
	require.NoError(t, check(good, nil, 3_000_000, 10))
	// not an anonymous operation: nothing to check (a deposit, a report, an empty call)
	require.NoError(t, check(depositInput(1), big.NewInt(1000), 1, 10))
	require.NoError(t, check(nil, nil, 0, 10))
	require.NoError(t, check([]byte{StageBOpReport, 1}, nil, 1, 10))
	// the causes which do not depend on the state
	err := check(good, big.NewInt(1), 3_000_000, 10)
	requireIs(t, err, ErrAnonMalformed)
	err = check(good, big.NewInt(0), stageBGasUnshield-1, 10)
	requireIs(t, err, ErrAnonGas)
	requireIs(t, err, ErrAnonMalformed)
	requireIs(t, check(good[:20], big.NewInt(0), 3_000_000, 10), ErrAnonMalformed)
	// the ones which do
	c.fake.fail = errors.New("no")
	err = check(good, big.NewInt(0), 3_000_000, 10)
	requireIs(t, err, ErrAnonInvalid)
	require.False(t, errors.Is(err, ErrAnonMalformed))
	c.fake.fail = nil
	// a spent nullifier
	_, _, err = c.evm(10, user, 1).Call(user, staking.Address, good, 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	before = c.root()
	requireIs(t, check(good, big.NewInt(0), 3_000_000, 11), ErrAnonInvalid)
	// the lane of the block it would be in
	c.cfg.ZBFT.StageB.AnonOther = 1
	next := c.unshieldOp(20) // (seals the root of the tree: the state before the check is taken after it)
	before = c.root()
	err = check(next, big.NewInt(0), 3_000_000, 10)
	require.True(t, errors.Is(err, staking.ErrLaneFull), "%v", err)
	require.NoError(t, check(next, big.NewInt(0), 3_000_000, 11), "the next block has room")
	// a chain which is not stage B: nothing to check
	cfg := *c.cfg
	z := *cfg.ZBFT
	z.StageB = nil
	cfg.ZBFT = &z
	require.NoError(t, CheckStageBTx(c.db, &cfg, user, good, big.NewInt(1), 0, 10))
	require.NoError(t, CheckStageBTx(c.db, nil, user, good, nil, 0, 10))
}

// The pre-pass of a block verifies at most the places of the lanes, whatever the block holds: the operations after them are invalid anyway,
// and a proposer must not make every validator verify the proofs of thousands of junk transactions.
func TestPreverifyStageBIsBoundedByTheLanes(t *testing.T) {
	c := stageBSetup(t)
	from := common.HexToAddress("0xaa")
	var froms []common.Address
	var datas [][]byte
	for i := uint64(0); i < 40; i++ {
		froms = append(froms, from)
		datas = append(datas, c.unshieldOp(100+i))
	}
	froms, datas = append(froms, from, from), append(datas, depositInput(1), nil) // not anonymous operations: not looked at
	c.fake.calls = nil
	require.Equal(t, 8, PreverifyStageB(c.db, c.cfg, 10, froms, datas), "the other lane holds 8 by default")
	require.Len(t, c.fake.calls, 8)
	c.cfg.ZBFT.StageB.AnonOther = 3
	c.fake.calls = nil
	require.Equal(t, 3, PreverifyStageB(c.db, c.cfg, 10, froms, datas))
	require.Len(t, c.fake.calls, 3)
	// the state is as it was, and a chain which is not stage B has no pass
	before := c.root()
	require.Equal(t, before, c.root())
	require.Zero(t, PreverifyStageB(c.db, nil, 10, froms, datas))
}
