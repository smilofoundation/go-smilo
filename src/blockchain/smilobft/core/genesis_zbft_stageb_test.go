package core

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

func stageBKeyBlob(t testing.TB, name string) hexutil.Bytes {
	raw, err := os.ReadFile("../consensus/zbft/stageb/testdata/" + name + ".json")
	require.NoError(t, err)
	var f struct {
		Alpha, Beta, Gamma, Delta string
		K                         []string
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	var blob []byte
	for _, s := range append([]string{f.Alpha, f.Beta, f.Gamma, f.Delta}, f.K...) {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		blob = append(blob, b...)
	}
	return blob
}

// stageBGenesisConfig is a valid stage B chain: seven notes, the first four with a key of the term 0.
func stageBGenesisConfig(t testing.TB) *params.ChainConfig {
	chainID := big.NewInt(61)
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, TermLength: 6000, TermFreeze: 60, UnbondingPeriod: 1000, SeatSize: big.NewInt(1000), RewardShareBps: 10000, MinSample: 8}
	b := &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 10}
	b.Keys = params.ZBFTStageBKeys{Register: stageBKeyBlob(t, "register"), Deposit: stageBKeyBlob(t, "deposit"), Exit: stageBKeyBlob(t, "exit"),
		Bond: stageBKeyBlob(t, "bond"), Unshield: stageBKeyBlob(t, "unshield")}
	p := staking.ParamsOf(chainID, z)
	for i := 0; i < 7; i++ {
		n := params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()}
		if i < 4 {
			sk, err := crypto.GenerateKey()
			require.NoError(t, err)
			bk, err := blst.RandKey()
			require.NoError(t, err)
			seal := crypto.PubkeyToAddress(sk.PublicKey)
			bls := bk.PublicKey().Marshal()
			msg := staking.AnonKeyMessage(p.ChainID, 0, seal, bls, common.Hash{}, common.BytesToHash(n.Commit), common.Address{})
			n.Key = &params.ZBFTStageBKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal()}
		}
		b.Notes = append(b.Notes, n)
	}
	z.StageB = b
	return &params.ChainConfig{ChainID: chainID, ZBFT: z}
}

// The genesis of a stage B chain: the committee of the term 0 is made of the keys of the notes (one vote each, no staker), the staking
// account holds the coin of the seats and its notes are in the tree, with a sealed root a first proof can name.
func TestZBFTStageBGenesis(t *testing.T) {
	cfg := stageBGenesisConfig(t)
	require.NoError(t, cfg.ZBFT.Check())
	g := &Genesis{Config: cfg, GasLimit: 30_000_000}
	block := g.ToBlock(nil)
	h := block.Header()
	require.Equal(t, 4, h.Epoch.Committee.Len())
	require.Equal(t, int64(4), h.Epoch.Committee.TotalVotingPower().Int64(), "one vote for each key")
	require.Equal(t, block.Hash(), g.ToBlock(nil).Hash(), "the same config makes the same block")

	db := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(db, triedb.HashDefaults)
	committed, err := g.Commit(db, tdb)
	require.NoError(t, err)
	require.Equal(t, block.Hash(), committed.Hash())
	st, err := state.New(committed.Root(), state.NewDatabase(tdb, nil))
	require.NoError(t, err)
	require.Equal(t, int64(7000), st.GetBalance(staking.Address).ToBig().Int64(), "seven seats of 1000")
	require.Equal(t, uint64(1), st.GetNonce(staking.Address))
	p := ZBFTStakingParams(cfg)
	l, err := ledger.New(st, p, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(7), l.Live())
	require.Equal(t, uint64(7), l.Notes())
	require.Equal(t, int64(7000), l.Shielded().Int64())
	require.Equal(t, uint64(4), staking.TermKeyCount(st, 0))
	require.Equal(t, uint64(0), staking.TermKeyCount(st, 1))

	// the committee of the term 0 from the state is the one of the header
	committee, err := ZBFTCommitteeOf(st, cfg, 1)
	require.NoError(t, err)
	require.Equal(t, 4, committee.Len())
	// the term 1 has no key yet: the committee of the epoch before stays (the engine logs it)
	_, err = ZBFTCommitteeOf(st, cfg, 6001)
	require.Error(t, err)

	// keys registered for the term 1 do not make its committee yet: the rule of the rotation is not built, and a handful of keys (or one)
	// must not become the committee of the chain
	v := acceptAll{}
	l, err = ledger.New(st, p, v)
	require.NoError(t, err)
	l.SealRoots()
	root := l.Root()
	for i := 0; i < 5; i++ {
		nf, commit := common.BigToHash(big.NewInt(int64(900+i))), common.BigToHash(big.NewInt(int64(950+i)))
		sk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		seal, bls := crypto.PubkeyToAddress(sk.PublicKey), bk.PublicKey().Marshal()
		relayer := common.HexToAddress("0xaa")
		msg := staking.AnonKeyMessage(p.ChainID, 1, seal, bls, nf, commit, relayer)
		sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
		require.NoError(t, err)
		_, err = l.Register(&ledger.RegisterArgs{Nullifier: nf, NewCommit: commit, Term: 1, NoteRoot: root,
			Key: staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}, Proof: &stageb.Proof{}}, relayer, 10)
		require.NoError(t, err)
	}
	require.Equal(t, uint64(5), staking.TermKeyCount(st, 1))
	_, err = ZBFTCommitteeOf(st, cfg, 6001)
	require.Error(t, err, "five keys are not a committee yet")
}

type acceptAll struct{}

func (acceptAll) VerifyRegister(*stageb.Proof, *stageb.RegisterInputs) error { return nil }
func (acceptAll) VerifyDeposit(*stageb.Proof, *stageb.DepositInputs) error   { return nil }
func (acceptAll) VerifyExit(*stageb.Proof, *stageb.ExitInputs) error         { return nil }
func (acceptAll) VerifyBond(*stageb.Proof, *stageb.BondInputs) error         { return nil }
func (acceptAll) VerifyUnshield(*stageb.Proof, *stageb.UnshieldInputs) error { return nil }

// The genesis refuses an alloc which gives coin to the reserved account, as on stage A.
func TestZBFTStageBGenesisRefusesAllocToTheAccount(t *testing.T) {
	cfg := stageBGenesisConfig(t)
	g := &Genesis{Config: cfg, GasLimit: 30_000_000, Alloc: map[common.Address]GenesisAccount{staking.Address: {Balance: big.NewInt(1)}}}
	require.Panics(t, func() { g.ToBlock(nil) })
}
