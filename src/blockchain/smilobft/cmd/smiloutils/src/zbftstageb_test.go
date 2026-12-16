package src

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/params"
)

// The tools of the holder of a stage B seat, through the ledger of the node: what they write is what the chain accepts, and what it
// refuses stays refused.

type apiState struct {
	storage map[common.Hash]common.Hash
	nonce   uint64
}

func (m *apiState) GetState(_ common.Address, k common.Hash) common.Hash { return m.storage[k] }
func (m *apiState) SetState(_ common.Address, k, v common.Hash) {
	if v == (common.Hash{}) {
		delete(m.storage, k)
		return
	}
	m.storage[k] = v
}
func (m *apiState) GetNonce(common.Address) uint64      { return m.nonce }
func (m *apiState) SetNonce(_ common.Address, n uint64) { m.nonce = n }

type yes struct{}

func (yes) VerifyRegister(*stageb.Proof, *stageb.RegisterInputs) error { return nil }
func (yes) VerifyDeposit(*stageb.Proof, *stageb.DepositInputs) error   { return nil }
func (yes) VerifyExit(*stageb.Proof, *stageb.ExitInputs) error         { return nil }
func (yes) VerifyBond(*stageb.Proof, *stageb.BondInputs) error         { return nil }
func (yes) VerifyUnshield(*stageb.Proof, *stageb.UnshieldInputs) error { return nil }

func runCLI(t *testing.T, args ...string) {
	t.Helper()
	require.NoError(t, runCLIErr(args...))
}

func runCLIErr(args ...string) error {
	app := cli.NewApp()
	app.Commands = []*cli.Command{StageBCommand}
	return app.Run(append([]string{"smiloutils", "zbftstageb"}, args...))
}

func num(n int64) common.Hash { return common.BigToHash(big.NewInt(n)) }

// chain: terms of 100 blocks, the registration closes 20 blocks before a term, a seat of 1000; the genesis notes are the given entries.
func chain(t *testing.T, id int64, notes []params.ZBFTStageBNote) (*apiState, *staking.Params, *ledger.Ledger) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5, Notes: notes}
	p := staking.ParamsOf(big.NewInt(id), z)
	db := &apiState{storage: map[common.Hash]common.Hash{}}
	_, err := ledger.InitGenesis(db, p)
	require.NoError(t, err)
	l, err := ledger.New(db, p, yes{})
	require.NoError(t, err)
	return db, p, l
}

// proofOf reads the three points of the proof of a fixture (any valid proof: the verifier of these tests accepts every one).
func proofOf(t *testing.T) []byte {
	raw, err := os.ReadFile("../../../consensus/zbft/stageb/testdata/register.json")
	require.NoError(t, err)
	var f struct{ A, B, C string }
	require.NoError(t, json.Unmarshal(raw, &f))
	var out []byte
	for _, s := range []string{f.A, f.B, f.C} {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		out = append(out, b...)
	}
	require.Len(t, out, ledger.ProofSize)
	_, err = stageb.NewProof(out)
	require.NoError(t, err)
	return out
}

func TestKeygenWritesAKeyOnlyTheOwnerReads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key.json")
	runCLI(t, "keygen", "--out", path)
	st, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "the file holds both secrets")
	var k StageBKeyFile
	require.NoError(t, readJSON(path, &k))
	_, err = k.check()
	require.NoError(t, err)
	kh, err := stageb.KeyHash(k.Seal, k.BLS)
	require.NoError(t, err)
	require.Equal(t, common.Hash(kh.Bytes()), k.KeyHash)
}

func TestAKeyWhosePartsDoNotBelongTogetherIsRefused(t *testing.T) {
	a, err := NewStageBKey()
	require.NoError(t, err)
	b, err := NewStageBKey()
	require.NoError(t, err)
	for name, k := range map[string]StageBKeyFile{
		"the seal key of another file": {Seal: a.Seal, SealKey: b.SealKey, BLS: a.BLS, BLSKey: a.BLSKey, KeyHash: a.KeyHash},
		"the BLS secret of another":    {Seal: a.Seal, SealKey: a.SealKey, BLS: a.BLS, BLSKey: b.BLSKey, KeyHash: a.KeyHash},
		"the BLS key of another":       {Seal: a.Seal, SealKey: a.SealKey, BLS: b.BLS, BLSKey: a.BLSKey, KeyHash: a.KeyHash},
		"the key hash of another":      {Seal: a.Seal, SealKey: a.SealKey, BLS: a.BLS, BLSKey: a.BLSKey, KeyHash: b.KeyHash},
		"no secret":                    {Seal: a.Seal, BLS: a.BLS, KeyHash: a.KeyHash},
	} {
		k := k
		_, err := k.check()
		require.Error(t, err, name)
		_, err = k.GenesisNote(big.NewInt(1337), num(100))
		require.Error(t, err, name)
		_, err = RegisterCalldata(&k, big.NewInt(1337), &PreparedRegister{Proof: make([]byte, ledger.ProofSize)})
		require.Error(t, err, name)
	}
}

// The genesis entry of the tool is a note and a key the genesis accepts, for the chain it was made for.
func TestGenesisNoteIsAcceptedByTheGenesisOfItsChainOnly(t *testing.T) {
	var notes []params.ZBFTStageBNote
	for i := 0; i < 5; i++ {
		k, err := NewStageBKey()
		require.NoError(t, err)
		n, err := k.GenesisNote(big.NewInt(1337), num(int64(100+i)))
		require.NoError(t, err)
		require.Equal(t, num(int64(100+i)).Bytes(), []byte(n.Commit))
		notes = append(notes, *n)
	}
	_, _, l := chain(t, 1337, notes)
	require.Equal(t, uint64(5), l.Notes())

	// the proof of possession is over the chain: the same entries on another chain are refused
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5, Notes: notes}
	_, err := ledger.InitGenesis(&apiState{storage: map[common.Hash]common.Hash{}}, staking.ParamsOf(big.NewInt(1338), z))
	require.Error(t, err)
	// a commitment which is not a field element is refused by the tool
	k, err := NewStageBKey()
	require.NoError(t, err)
	_, err = k.GenesisNote(big.NewInt(1337), common.HexToHash("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"))
	require.Error(t, err)
}

// A registration the tool made is accepted by the ledger, once; with another relayer, term, nullifier or commitment the proofs of the key
// do not hold.
func TestRegisterCalldataIsAcceptedByTheLedger(t *testing.T) {
	holder, err := NewStageBKey() // the key of the genesis note, so the note has a key in the term 0
	require.NoError(t, err)
	genesis, err := holder.GenesisNote(big.NewInt(1337), num(100))
	require.NoError(t, err)
	_, p, l := chain(t, 1337, []params.ZBFTStageBNote{*genesis})
	next, err := NewStageBKey() // the key of the term 1
	require.NoError(t, err)
	relayer := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	prep := &PreparedRegister{Nullifier: num(555), NewCommit: num(556), Term: 1, NoteRoot: l.Root(), Relayer: relayer, Proof: proofOf(t)}

	data, err := RegisterCalldata(next, p.ChainID, prep)
	require.NoError(t, err)
	require.Equal(t, byte(0x11), data[0])
	require.Len(t, data, 1+ledger.RegisterSize)
	args, err := ledger.DecodeRegister(data[1:])
	require.NoError(t, err)
	require.Equal(t, next.Seal, args.Key.Seal)

	// refused: the key proofs are over another relayer, term, nullifier or commitment
	for name, mutate := range map[string]func(a *ledger.RegisterArgs) (common.Address, uint64){
		"another relayer": func(a *ledger.RegisterArgs) (common.Address, uint64) { return common.HexToAddress("0xbb"), 5 },
		"another nullifier": func(a *ledger.RegisterArgs) (common.Address, uint64) {
			a.Nullifier = num(777)
			return relayer, 5
		},
		"another commitment": func(a *ledger.RegisterArgs) (common.Address, uint64) {
			a.NewCommit = num(778)
			return relayer, 5
		},
	} {
		_, fresh, fl := chain(t, 1337, []params.ZBFTStageBNote{*genesis})
		_ = fresh
		a, err := ledger.DecodeRegister(data[1:])
		require.NoError(t, err)
		who, h := mutate(a)
		_, err = fl.Register(a, who, h)
		require.Error(t, err, name)
		require.True(t, errors.Is(err, staking.ErrBadSealSig), "%s: %v", name, err)
	}
	// accepted: the relayer and the data are the ones the key signed
	a, err := ledger.DecodeRegister(data[1:])
	require.NoError(t, err)
	res, err := l.Register(a, relayer, 5)
	require.NoError(t, err)
	require.Len(t, res.Leaves, 1)
	require.Equal(t, prep.NewCommit, res.Leaves[0].Commit)
	// a copy is refused: the nullifier is spent
	_, err = l.Register(a, relayer, 5)
	require.Error(t, err)
}

func TestRegisterCalldataRefusesABadProofLength(t *testing.T) {
	k, err := NewStageBKey()
	require.NoError(t, err)
	_, err = RegisterCalldata(k, big.NewInt(1337), &PreparedRegister{Proof: hexutil.Bytes(make([]byte, 255))})
	require.Error(t, err)
	_, err = RegisterCalldata(k, big.NewInt(1337), &PreparedRegister{Proof: hexutil.Bytes(make([]byte, 257))})
	require.Error(t, err)
}

// The command line does what the functions do: the files it writes are the files it reads.
func TestCommandLineFlow(t *testing.T) {
	dir := t.TempDir()
	key, key2, note, prep, out := filepath.Join(dir, "key.json"), filepath.Join(dir, "key2.json"), filepath.Join(dir, "note.json"), filepath.Join(dir, "prep.json"), filepath.Join(dir, "calldata.hex")
	runCLI(t, "keygen", "--out", key)
	runCLI(t, "keygen", "--out", key2) // the key of the next term
	runCLI(t, "genesis-note", "--key", key, "--chain-id", "1337", "--commit", num(100).Hex(), "--out", note)
	var n params.ZBFTStageBNote
	require.NoError(t, readJSON(note, &n))
	require.Equal(t, num(100).Bytes(), []byte(n.Commit))
	require.NotNil(t, n.Key)
	_, _, l := chain(t, 1337, []params.ZBFTStageBNote{n})
	require.Equal(t, uint64(1), l.Notes())

	relayer := common.HexToAddress("0xaa")
	require.NoError(t, writeJSON(prep, &PreparedRegister{Nullifier: num(5), NewCommit: num(6), Term: 1, NoteRoot: l.Root(), Relayer: relayer, Proof: proofOf(t)}, 0o644))
	runCLI(t, "register-calldata", "--key", key2, "--chain-id", "1337", "--prepared", prep, "--out", out)
	raw, err := os.ReadFile(out)
	require.NoError(t, err)
	data, err := hexutil.Decode(string(raw[:len(raw)-1]))
	require.NoError(t, err)
	a, err := ledger.DecodeRegister(data[1:])
	require.NoError(t, err)
	_, err = l.Register(a, relayer, 5)
	require.NoError(t, err)
}

// A key file may hold the only copy of a secret: no output of the tool is written over a file, and a commitment which is not 32 bytes
// is an error and not a number padded with zeros (a genesis note whose commitment is another one cannot be spent).
func TestNoOutputOverwritesAFileAndACommitIsThirtyTwoBytes(t *testing.T) {
	dir := t.TempDir()
	key, note := filepath.Join(dir, "key.json"), filepath.Join(dir, "note.json")
	runCLI(t, "keygen", "--out", key)
	before, err := os.ReadFile(key)
	require.NoError(t, err)
	require.Error(t, runCLIErr("keygen", "--out", key))
	after, err := os.ReadFile(key)
	require.NoError(t, err)
	require.Equal(t, before, after, "the key which exists is still there")

	for _, bad := range []string{"0x64", "0x" + strings.Repeat("0", 63), strings.Repeat("0", 66), "zz", ""} {
		require.Error(t, runCLIErr("genesis-note", "--key", key, "--chain-id", "1337", "--commit", bad, "--out", note), bad)
	}
	_, err = os.Stat(note)
	require.True(t, os.IsNotExist(err))
	runCLI(t, "genesis-note", "--key", key, "--chain-id", "1337", "--commit", num(100).Hex(), "--out", note)
	require.Error(t, runCLIErr("genesis-note", "--key", key, "--chain-id", "1337", "--commit", num(100).Hex(), "--out", note), "the note exists")
}
