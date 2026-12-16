package ledger

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The settlement end to end through the ledger: the keys of the genesis serve the term 0, the fees of the term are in the pool, the
// settlement closes the verdict list of the term 0, and the operations then see it: the registration for the term 2 opens and names the
// new accumulator and the judged count, the rewards are coin the turnstile lets out.
func TestSettlementOpensTheNextRegistrationAndFeedsShielded(t *testing.T) {
	e := newEnv(t)
	e.p.UnbondingPeriod = 30 // the evidence window of the term 0 closes at the block 130: the term 2 can register from 131
	keys := staking.TermKeys(e.db, 0)
	require.Len(t, keys, 4)
	seals := make([]common.Address, len(keys))
	for i, k := range keys {
		seals[i] = k.Seal
	}
	staking.AddToRewardPool(e.db, e.p, 5, big.NewInt(400))
	for h := uint64(1); h <= 10; h++ {
		staking.Measure(e.db, e.p, h, seals, func(int) bool { return true })
	}
	staking.FoldEpoch(e.db, e.p, 10, seals)

	// the verdict list of the term 0 is not out: the term 2 cannot register yet (a registration for the term k needs the list of the term k-2)
	nf, commit := num(900), num(901)
	_, err := e.register(e.regArgs(2, nf, commit), 125)
	requireIs(t, err, ErrNotJudged)

	for h := uint64(100); h <= 130; h++ {
		require.NoError(t, staking.SettleStageB(e.db, e.p, h))
	}
	require.Equal(t, uint64(0), e.l.verd.JudgedCount(), "the window is open until the block 130")
	require.NoError(t, staking.SettleStageB(e.db, e.p, 131))
	require.Equal(t, uint64(1), e.l.verd.JudgedCount())
	require.Equal(t, uint64(4), e.l.verd.Count(0))
	for i := uint64(0); i < 4; i++ {
		r, ok := e.l.verd.Record(0, i)
		require.True(t, ok)
		require.Equal(t, int64(100), r.Reward.Int64(), "400 over 4 active keys")
		require.Zero(t, r.Rate)
	}
	require.Equal(t, int64(7400), e.l.Shielded().Int64(), "the seats of the genesis and the rewards")

	// the registration of the term 2 now opens, and its proof is checked against the accumulator which holds the list of the term 0
	a := e.regArgs(2, nf, commit)
	_, err = e.register(a, 140)
	require.NoError(t, err)
	acc := e.l.verd.Acc()
	require.Equal(t, bigOf(eh(acc)), e.v.last[5], "the accumulator is an input of the proof")
	require.Equal(t, big.NewInt(1), e.v.last[6], "and so is the number of lists")
	root := e.l.verd.Root(0)
	require.NotEqual(t, bigOf(eh(root)), bigOf(eh(stageb.EmptyRootOf(stageb.VerdictDepth))), "the list of the term 0 is not empty")

	// the reward is coin the turnstile lets out: the notes may take out the seats, the rewards, minus the fee of the registration
	require.Equal(t, int64(7390), e.l.Shielded().Int64())
	root2 := e.sealed()
	to := common.HexToAddress("0xcafe")
	un := func(n uint64, amount int64) error {
		_, err := e.l.Unshield(&UnshieldArgs{Nullifier: num(n), NewChange: num(n + 1000), NoteRoot: root2, Amount: big.NewInt(amount), Address: to, Proof: noProof}, relayer)
		return err
	}
	requireIs(t, un(1, 7381), ErrTurnstile, "one coin more than the notes and the rewards hold, with the fee")
	require.NoError(t, un(2, 7380))
	require.Equal(t, int64(0), e.l.Shielded().Int64())
}

// BenchmarkSettleChunk is one block of the settlement of a term of 64 keys on a real state database (the cost the document gives for a
// block of the settlement: the append to the verdict tree, the record, the deletion of the key).
func BenchmarkSettleChunk(b *testing.B) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5}
	p := staking.ParamsOf(chainID, z)
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(b, err)
	staking.Init(db)
	seals := make([]common.Address, 64)
	for i := range seals {
		nk, err := crypto.GenerateKey()
		require.NoError(b, err)
		bk, err := blst.RandKey()
		require.NoError(b, err)
		seal, bls := crypto.PubkeyToAddress(nk.PublicKey), bk.PublicKey().Marshal()
		nf, commit := common.Hash{}, num(uint64(i+1))
		msg := staking.AnonKeyMessage(p.ChainID, 0, seal, bls, nf, commit, common.Address{})
		sig, err := crypto.Sign(crypto.Keccak256(msg), nk)
		require.NoError(b, err)
		require.NoError(b, staking.RegisterAnonKey(db, p, 0, nf, commit, common.Address{}, staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}))
		seals[i] = seal
	}
	staking.AddToRewardPool(db, p, 5, big.NewInt(6400))
	for h := uint64(1); h <= 10; h++ {
		staking.Measure(db, p, h, seals, func(int) bool { return true })
	}
	staking.FoldEpoch(db, p, 10, seals)
	h := p.EvidenceEnd(0) + 1
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := db.Snapshot()
		if err := staking.SettleStageB(db, p, h); err != nil {
			b.Fatal(err)
		}
		db.RevertToSnapshot(snap)
	}
}
