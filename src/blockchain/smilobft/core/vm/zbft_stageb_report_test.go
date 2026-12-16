package vm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The report of an equivocation of a stage B key (operation 0x15): the evidence is the one of stage A, the key is marked guilty with its
// rate, the reporter is paid the report-reward from the pool of the term of the key, and every refusal leaves the state as it was.

type reportKey struct {
	seal common.Address
	sk   blst.SecretKey
}

// reportChain registers a key for the term 1 (a registration of the ledger, with the proofs of possession), puts coin in the pool of
// the term and in the account (the pool is coin of the account), and sets the report-reward.
func reportChain(t *testing.T, pool, reward int64) (*stageBChain, reportKey) {
	c := stageBSetup(t)
	c.cfg.ZBFT.StageB.ReportReward = big.NewInt(reward)
	c.p = staking.ParamsOf(c.cfg.ChainID, c.cfg.ZBFT)
	nk, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal, bls := crypto.PubkeyToAddress(nk.PublicKey), bk.PublicKey().Marshal()
	nf, commit, relayer := common.BigToHash(big.NewInt(7)), common.BigToHash(big.NewInt(8)), common.Address{0xaa}
	msg := staking.AnonKeyMessage(c.p.ChainID, 1, seal, bls, nf, commit, relayer)
	sig, err := crypto.Sign(crypto.Keccak256(msg), nk)
	require.NoError(t, err)
	require.NoError(t, staking.RegisterAnonKey(c.db, c.p, 1, nf, commit, relayer, staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}))
	if pool > 0 {
		staking.AddToRewardPool(c.db, c.p, 105, big.NewInt(pool)) // the pool of the term 1
		c.db.AddBalance(staking.Address, uint256.NewInt(uint64(pool)), big.NewInt(0), tracing.BalanceChangeUnspecified)
	}
	return c, reportKey{seal, bk}
}

func (k reportKey) evidence(t *testing.T, height uint64) []byte {
	vote := func(value common.Hash) staking.Statement {
		in := message.VoteSignatureInput(height, 0, message.PrevoteCode, value)
		return staking.Statement{Code: message.PrevoteCode, Height: height, Round: 0, Value: value, Sig: k.sk.Sign(in[:]).Marshal()}
	}
	raw, err := staking.EncodeEvidence(staking.EvidenceFor(k.seal, vote(common.Hash{0xaa}), vote(common.Hash{0xbb})))
	require.NoError(t, err)
	return append([]byte{StageBOpReport}, raw...)
}

func TestStageBReportPaysTheReporterAndMarksTheKey(t *testing.T) {
	c, k := reportChain(t, 500, 30)
	reporter := common.HexToAddress("0xee")
	accountBefore := c.db.GetBalance(staking.Address).ToBig().Int64()
	out, left, err := c.evm(150, reporter, 1).Call(reporter, staking.Address, k.evidence(t, 110), 1_000_000, uint256.NewInt(0), false)
	require.NoError(t, err, string(out))
	require.Equal(t, uint64(1_000_000-stageBGasReport), left)
	require.Equal(t, int64(30), c.db.GetBalance(reporter).ToBig().Int64(), "the reward is paid at once, from the account")
	require.Equal(t, accountBefore-30, c.db.GetBalance(staking.Address).ToBig().Int64())
	require.Equal(t, int64(470), staking.RewardPool(c.db, 1).Int64(), "from the pool of the term of the key")
	rate, guilty := staking.GuiltyRate(c.db, k.seal)
	require.True(t, guilty)
	require.Equal(t, uint64(1000), rate, "the base rate, the default of 1000 basis points")
	logs := c.db.GetLogs(common.Hash{}, 0, common.Hash{}, 0)
	require.Len(t, logs, 1)
	require.Equal(t, stageBGuiltyTopic, logs[0].Topics[0])
	require.Equal(t, common.BytesToHash(k.seal.Bytes()), logs[0].Topics[1])
	require.Equal(t, common.BigToHash(big.NewInt(1000)).Bytes(), logs[0].Data)
	// the coin in the account still covers what the notes may take out and what the pools hold
	l, err := ledger.New(c.db, c.p, nil)
	require.NoError(t, err)
	owed := l.Shielded().Int64() + staking.ReadTotals(c.db).Rewards.Int64()
	require.GreaterOrEqual(t, c.db.GetBalance(staking.Address).ToBig().Int64(), owed)

	// the same key again: refused, nothing moves
	before := c.root()
	out, _, err = c.evm(151, reporter, 2).Call(reporter, staking.Address, k.evidence(t, 111), 1_000_000, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), "guilty before")
	require.Equal(t, before, c.root())
	require.Equal(t, int64(30), c.db.GetBalance(reporter).ToBig().Int64())
}

func TestStageBReportRefusals(t *testing.T) {
	c, k := reportChain(t, 500, 30)
	reporter := common.HexToAddress("0xee")
	c.db.AddBalance(reporter, uint256.NewInt(10), big.NewInt(0), tracing.BalanceChangeUnspecified)
	call := func(input []byte, value uint64, gas uint64, height uint64) ([]byte, error) {
		before := c.root()
		out, _, err := c.evm(height, reporter, 1).Call(reporter, staking.Address, input, gas, uint256.NewInt(value), false)
		require.Equal(t, before, c.root(), "a refused report leaves the state root as it was")
		return out, err
	}
	good := k.evidence(t, 110)
	out, err := call(good, 1, 1_000_000, 150)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), errStakingNoValue.Error())
	_, err = call(good, 0, 100_000, 150)
	require.Equal(t, ErrOutOfGas, err)
	out, err = call(good[:len(good)-3], 0, 1_000_000, 150)
	require.Equal(t, ErrExecutionReverted, err)
	require.NotEmpty(t, out)
	out, err = call([]byte{StageBOpReport}, 0, 1_000_000, 150)
	require.Equal(t, ErrExecutionReverted, err)
	require.NotEmpty(t, out)
	// the statement is of a block not made yet, or too old (the window is the unbonding period, 100 blocks)
	_, err = call(k.evidence(t, 150), 0, 1_000_000, 150)
	require.Equal(t, ErrExecutionReverted, err)
	_, err = call(k.evidence(t, 110), 0, 1_000_000, 211)
	require.Equal(t, ErrExecutionReverted, err)
	// a statement of the term 0, the key is of the term 1
	out, err = call(k.evidence(t, 50), 0, 1_000_000, 100)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), "was not the key of the term")
	// an unknown key
	bad := common.Address{0x99}
	k2 := reportKey{bad, k.sk}
	out, err = call(k2.evidence(t, 110), 0, 1_000_000, 150)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), "not a registered term key")
	require.Equal(t, int64(10), c.db.GetBalance(reporter).ToBig().Int64(), "nothing was paid")

	// the calls which are not Call do not run it
	evm := c.evm(150, reporter, 1)
	before := c.root()
	_, _, err = evm.DelegateCall(reporter, reporter, staking.Address, good, 1_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = evm.CallCode(reporter, staking.Address, good, 1_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = evm.StaticCall(reporter, staking.Address, good, 1_000_000, false)
	require.NoError(t, err)
	require.Equal(t, before, c.root())
	_, guilty := staking.GuiltyRate(c.db, k.seal)
	require.False(t, guilty)
}

// With no reward configured, or an empty pool, the key is still marked and nothing is paid; the account is never asked for coin it has not.
func TestStageBReportWithoutRewardOrPool(t *testing.T) {
	for name, tc := range map[string]struct{ pool, reward int64 }{"no reward": {500, 0}, "empty pool": {0, 30}} {
		c, k := reportChain(t, tc.pool, tc.reward)
		reporter := common.HexToAddress("0xee")
		out, _, err := c.evm(150, reporter, 1).Call(reporter, staking.Address, k.evidence(t, 110), 1_000_000, uint256.NewInt(0), false)
		require.NoError(t, err, name+": "+string(out))
		require.Zero(t, c.db.GetBalance(reporter).Sign(), name)
		_, guilty := staking.GuiltyRate(c.db, k.seal)
		require.True(t, guilty, name)
		require.Equal(t, tc.pool, staking.RewardPool(c.db, 1).Int64(), name)
	}
}

// The account holds less than it owes (it cannot): the reward is not paid and the report is refused, not half done.
func TestStageBReportAccountHoldsLess(t *testing.T) {
	c, k := reportChain(t, 500, 30)
	c.db.SubBalance(staking.Address, c.db.GetBalance(staking.Address), big.NewInt(0), tracing.BalanceChangeUnspecified)
	reporter := common.HexToAddress("0xee")
	before := c.root()
	out, _, err := c.evm(150, reporter, 1).Call(reporter, staking.Address, k.evidence(t, 110), 1_000_000, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), "holds less coin")
	require.Equal(t, before, c.root())
	_, guilty := staking.GuiltyRate(c.db, k.seal)
	require.False(t, guilty)
}
