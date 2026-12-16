package core

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	// the rotation to the term 1 is not decided: no committee (a state the config forbids at that block, so an error and not the old committee)
	_, err = ZBFTCommitteeOf(st, cfg, 6001)
	require.True(t, errors.Is(err, staking.ErrRotationUndecided), "%v", err)
	// the term 0 and every block inside a term are not asked for a rotation
	_, err = ZBFTCommitteeOf(st, cfg, 31)
	require.NoError(t, err)

	// keys registered for the term 1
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
	require.True(t, errors.Is(err, staking.ErrRotationUndecided), "five keys are not a committee until the rotation is decided: %v", err)
	// the registration closes at the block 5940 (6000 + 1 - 60 - 1): five of the seven live seats are above two thirds
	for n := uint64(5939); n <= 5940; n++ {
		_, decided, accepted := staking.DecideRotation(st, p, n, l.Live())
		require.Equal(t, n == 5940, decided, "block %d", n)
		require.Equal(t, n == 5940, accepted)
	}
	c, err := ZBFTCommitteeOf(st, cfg, 6001)
	require.NoError(t, err)
	require.Equal(t, 5, c.Len(), "the five keys are the committee of the term 1, one vote each")
	require.Equal(t, int64(5), c.TotalVotingPower().Int64())
	// inside the term the committee is the same one (the epoch ends at 6030)
	again, err := ZBFTCommitteeOf(st, cfg, 6031)
	require.NoError(t, err)
	require.Equal(t, 5, again.Len())
}

func stageBStateOf(t *testing.T) (*state.StateDB, *params.ChainConfig, *staking.Params) {
	cfg := stageBGenesisConfig(t)
	g := &Genesis{Config: cfg, GasLimit: 30_000_000}
	db := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(db, triedb.HashDefaults)
	committed, err := g.Commit(db, tdb)
	require.NoError(t, err)
	st, err := state.New(committed.Root(), state.NewDatabase(tdb, nil))
	require.NoError(t, err)
	return st, cfg, ZBFTStakingParams(cfg)
}

// A rotation which was refused has no committee (the error says why: the chain stops there), a recovery fork which names keys makes one,
// the committee is made of the named keys only.
func TestZBFTCommitteeOfAStageBTermAfterARefusedRotation(t *testing.T) {
	st, cfg, p := stageBStateOf(t)
	l, err := ledger.New(st, p, acceptAll{})
	require.NoError(t, err)
	l.SealRoots()
	root := l.Root()
	var all []staking.NamedKey
	for i := 0; i < 4; i++ { // four of seven: below two thirds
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
		all = append(all, staking.NamedKey{Seal: seal, BLS: bls})
	}
	_, decided, accepted := staking.DecideRotation(st, p, 5940, l.Live())
	require.True(t, decided)
	require.False(t, accepted)
	for _, next := range []uint64{6001, 6031, 12001} {
		_, err = ZBFTCommitteeOf(st, cfg, next)
		if next == 12001 {
			require.True(t, errors.Is(err, staking.ErrRotationUndecided), "the term 2 is not decided: %v", err)
		} else {
			require.True(t, errors.Is(err, staking.ErrRotationRefused), "%d: %v", next, err)
		}
	}
	// a recovery fork names four other keys: they are the committee for the whole term, the registered ones are not
	var fresh []staking.NamedKey
	for i := 0; i < 4; i++ {
		sk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		fresh = append(fresh, staking.NamedKey{Seal: crypto.PubkeyToAddress(sk.PublicKey), BLS: bk.PublicKey().Marshal()})
	}
	require.NoError(t, staking.NameKeys(st, p, 1, fresh))
	for _, next := range []uint64{6001, 6031, 11971} {
		c, err := ZBFTCommitteeOf(st, cfg, next)
		require.NoError(t, err, "%d", next)
		require.Equal(t, 4, c.Len())
		for i, m := range c.Members {
			require.Equal(t, fresh[i].Seal, m.Address, "the order of the fork")
		}
	}
	// a fork which names more keys than the registered ones: the committee is the named keys, in the order of the fork
	require.NoError(t, staking.NameKeys(st, p, 1, append(append([]staking.NamedKey{}, fresh...), all[0], all[1])))
	c, err := ZBFTCommitteeOf(st, cfg, 6001)
	require.NoError(t, err)
	require.Equal(t, 6, c.Len())
	// a stage A chain asks nothing of the rotation
	require.Equal(t, staking.RotationAccepted, staking.RotationOf(st, 0))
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

// The cost of the draw of the committee of a term at the end of its last epoch, on a real state database: every key of the term is read
// (the list, the record of the seal address) and the committee is drawn by the seed. The keys are named by a fork (the same reads as the
// keys of a registration, which are written in the same slots; named for the term 0 so that the seed of its epoch exists).
func BenchmarkZBFTCommitteeOfStageBTerm(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			cfg := stageBGenesisConfig(b)
			cfg.ZBFT.MaxCommitteeSize = 100
			g := &Genesis{Config: cfg, GasLimit: 30_000_000}
			db := rawdb.NewMemoryDatabase()
			tdb := triedb.NewDatabase(db, triedb.HashDefaults)
			committed, err := g.Commit(db, tdb)
			require.NoError(b, err)
			st, err := state.New(committed.Root(), state.NewDatabase(tdb, nil))
			require.NoError(b, err)
			p := ZBFTStakingParams(cfg)
			staking.InitSeeds(st, p)
			keys := make([]staking.NamedKey, n)
			for i := range keys {
				bk, err := blst.RandKey()
				require.NoError(b, err)
				keys[i] = staking.NamedKey{Seal: common.BigToAddress(big.NewInt(int64(1_000_000 + i))), BLS: bk.PublicKey().Marshal()}
			}
			require.NoError(b, staking.NameKeys(st, p, 0, keys))
			// commit the state, so that the reads are the ones of a node (the trie and the database), not of a pending state
			root, err := st.Commit(1, false)
			require.NoError(b, err)
			require.NoError(b, tdb.Commit(root, false))
			st, err = state.New(root, state.NewDatabase(tdb, nil))
			require.NoError(b, err)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				fresh, err := state.New(root, state.NewDatabase(tdb, nil))
				require.NoError(b, err)
				c, err := ZBFTCommitteeOf(fresh, cfg, 31)
				require.NoError(b, err)
				require.Equal(b, 100, c.Len())
			}
		})
	}
}
