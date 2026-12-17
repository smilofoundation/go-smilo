package backend

import (
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// The reader of stage B for wallets, over a ledger in memory: the numbers a wallet puts in its proofs, the genesis notes and the pages of
// the verdict records.

type apiMem struct {
	storage map[common.Hash]common.Hash
	nonce   uint64
}

func (m *apiMem) GetState(_ common.Address, k common.Hash) common.Hash { return m.storage[k] }
func (m *apiMem) SetState(_ common.Address, k, v common.Hash) {
	if v == (common.Hash{}) {
		delete(m.storage, k)
		return
	}
	m.storage[k] = v
}
func (m *apiMem) GetNonce(common.Address) uint64      { return m.nonce }
func (m *apiMem) SetNonce(_ common.Address, n uint64) { m.nonce = n }

func apiElem(n uint64) fr.Element { var e fr.Element; e.SetUint64(n); return e }

// apiView: a stage B chain of terms of 100 blocks (the registration of a term closes 20 blocks before it), 7 genesis notes, 4 of them
// with a key of the term 0, a seat of 1000, a fee of 10 and a floor of 80%, at the block `height`.
func apiView(t *testing.T, height uint64) *stageBView {
	t.Helper()
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5}
	chain := big.NewInt(1337)
	p := staking.ParamsOf(chain, z)
	for i := 0; i < 7; i++ {
		n := params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()}
		if i < 4 {
			sk, err := crypto.GenerateKey()
			require.NoError(t, err)
			bk, err := blst.RandKey()
			require.NoError(t, err)
			seal, bls := crypto.PubkeyToAddress(sk.PublicKey), bk.PublicKey().Marshal()
			msg := staking.AnonKeyMessage(chain, 0, seal, bls, common.Hash{}, common.BytesToHash(n.Commit), common.Address{})
			n.Key = &params.ZBFTStageBKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal()}
		}
		z.StageB.Notes = append(z.StageB.Notes, n)
	}
	db := &apiMem{storage: map[common.Hash]common.Hash{}}
	_, err := ledger.InitGenesis(db, p)
	require.NoError(t, err)
	l, err := ledger.New(db, p, nil)
	require.NoError(t, err)
	return &stageBView{header: &types.Header{Number: new(big.Int).SetUint64(height)}, db: db, p: p, l: l}
}

// settle writes n records into the list of a term, the way the settlement does (a key hash, a reward, a rate).
func settle(t *testing.T, v *stageBView, term, n uint64) {
	t.Helper()
	for i := uint64(0); i < n; i++ {
		_, err := v.l.Verdicts().AddRecord(term, apiElem(1000+term*100000+i), big.NewInt(int64(7*i)), i%300)
		require.NoError(t, err)
	}
}

func TestStageBInfo(t *testing.T) {
	v := apiView(t, 5)
	info := v.info()
	require.Equal(t, uint64(5), uint64(info.Number))
	require.Equal(t, uint64(7), uint64(info.NoteCount))
	require.Equal(t, uint64(7), uint64(info.GenesisNotes), "the genesis notes are the first leaves")
	require.Equal(t, uint64(0), uint64(info.JudgedCount))
	require.Equal(t, uint64(7), uint64(info.Live))
	require.Equal(t, big.NewInt(7000), (*big.Int)(info.Shielded))
	require.Equal(t, big.NewInt(1000), (*big.Int)(info.SeatSize))
	require.Equal(t, big.NewInt(800), (*big.Int)(info.SeatFloor), "80% of a seat")
	require.Equal(t, big.NewInt(10), (*big.Int)(info.RelayFee))
	d, err := stageb.Domain(big.NewInt(1337))
	require.NoError(t, err)
	require.Equal(t, common.Hash(d.Bytes()), info.Domain)
	require.Equal(t, v.l.Root(), info.NoteRoot)
	require.Equal(t, v.l.VerdictAcc(), info.VerdictAcc)
	require.Equal(t, uint64(0), uint64(info.Term), "the block 6 is in the term 0")
	require.Equal(t, uint64(100), uint64(info.TermEnd), "the term 0 ends at the block 100")
	require.Equal(t, uint64(5), uint64(info.RegMargin))
	require.True(t, info.NewNotesOpen)
	require.Equal(t, uint64(1), uint64(info.Registration.Term))
	require.True(t, info.Registration.Open)
	require.Equal(t, uint64(81), uint64(info.Registration.CloseBlock), "the term 1 starts at 101, the freeze is 20")
	// the gas LIMIT: the cost of the operation, 21,000 and 68 gas for each byte of its calldata (the operation byte and the body)
	for name, op := range map[string]uint64{
		"deposit":  1_000_000 + 21_000 + 68*(1+ledger.DepositSize),
		"register": 1_600_000 + 21_000 + 68*(1+ledger.RegisterSize),
		"exit":     1_300_000 + 21_000 + 68*(1+ledger.ExitSize),
		"bond":     1_300_000 + 21_000 + 68*(1+ledger.BondSize),
		"unshield": 1_300_000 + 21_000 + 68*(1+ledger.UnshieldSize)} {
		require.Equal(t, op, uint64(info.Gas[name]), name)
	}
	require.Len(t, info.Gas, 5)
	require.Equal(t, uint64(4), uint64(info.Settling.Keys), "the four keys of the term 0")
	require.Equal(t, uint64(0), uint64(info.Settling.Written))

	// the reg-margin closes the new notes 25 blocks before the term ends (the freeze 20 and the margin 5), the freeze closes the
	// registration of the next term 20 blocks before it starts; the block 101 is in the term 1, which has a window of its own
	for _, c := range []struct {
		head             uint64
		open, newNotesOk bool
	}{{74, true, true}, {75, true, false}, {79, true, false}, {80, false, false}, {99, false, false}, {100, true, true}} {
		in := apiView(t, c.head).info()
		require.Equal(t, c.open, in.Registration.Open, "registration at the head %d", c.head)
		require.Equal(t, c.newNotesOk, in.NewNotesOpen, "new notes at the head %d", c.head)
	}
	// the genesis commitments of the tree are in the order of the genesis
	notes := v.l.GenesisNotes()
	require.Len(t, notes, 7)
	require.Equal(t, common.BigToHash(big.NewInt(103)), notes[3])
}

func TestStageBSettlingFollowsTheList(t *testing.T) {
	v := apiView(t, 205)
	settle(t, v, 0, 2)
	in := v.info()
	require.Equal(t, uint64(0), uint64(in.Settling.Term))
	require.Equal(t, uint64(2), uint64(in.Settling.Written))
	require.Equal(t, uint64(4), uint64(in.Settling.Keys))
	settle(t, v, 0, 0)
	_, err := v.l.Verdicts().Complete(0)
	require.NoError(t, err)
	in = v.info()
	require.Equal(t, uint64(1), uint64(in.JudgedCount))
	require.Equal(t, uint64(1), uint64(in.Settling.Term), "the term judged next")
	require.Equal(t, uint64(0), uint64(in.Settling.Written))
	require.Equal(t, v.l.VerdictAcc(), in.VerdictAcc)
	require.NotEqual(t, common.Hash{}, in.VerdictAcc)
}

func TestStageBRecordsPaging(t *testing.T) {
	v := apiView(t, 205)
	settle(t, v, 0, 300) // more than a page
	settle(t, v, 1, 0)

	// the list is not closed: no root, the records so far
	page, err := v.records(0, 0, 256)
	require.NoError(t, err)
	require.False(t, page.Complete)
	require.Nil(t, page.Root, "a partial root is of no use to a wallet")
	require.Equal(t, uint64(300), uint64(page.Count))
	require.Len(t, page.Records, 256)
	require.Equal(t, uint64(0), uint64(page.Records[0].Index))
	require.Equal(t, uint64(255), uint64(page.Records[255].Index))

	// a record is what the settlement kept
	rec, ok := v.l.Verdicts().Record(0, 17)
	require.True(t, ok)
	got := page.Records[17]
	require.Equal(t, common.Hash(rec.KeyHash.Bytes()), got.KeyHash)
	require.Equal(t, rec.Reward, (*big.Int)(got.Reward))
	require.Equal(t, rec.Rate, uint64(got.Rate))
	require.Equal(t, big.NewInt(7*17), (*big.Int)(got.Reward))
	require.Equal(t, uint64(17), uint64(got.Rate))
	require.Equal(t, uint64(299%300), uint64(299), "sanity")

	// the next page ends at the last key
	page, err = v.records(0, 256, 256)
	require.NoError(t, err)
	require.Len(t, page.Records, 44)
	require.Equal(t, uint64(256), uint64(page.Records[0].Index))
	require.Equal(t, uint64(299), uint64(page.Records[43].Index))
	require.Equal(t, uint64(299), uint64(page.Records[43].Rate))

	// edges: from at the count, past it, a count of zero, a count which would overflow from+count
	for _, c := range []struct{ from, count uint64 }{{300, 10}, {301, 10}, {1 << 63, 1}, {^uint64(0), 256}, {0, 0}, {299, 0}} {
		page, err = v.records(0, c.from, c.count)
		require.NoError(t, err)
		require.Empty(t, page.Records, "from %d count %d", c.from, c.count)
		require.NotNil(t, page.Records, "an empty page is [] and not null")
	}
	page, err = v.records(0, 299, 256)
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	page, err = v.records(0, 298, 2)
	require.NoError(t, err)
	require.Len(t, page.Records, 2)
	page, err = v.records(0, 298, 1)
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	require.Equal(t, uint64(298), uint64(page.Records[0].Index))

	// a term which is not begun has no keys
	page, err = v.records(5, 0, 10)
	require.NoError(t, err)
	require.Empty(t, page.Records)
	require.Equal(t, uint64(0), uint64(page.Count))
	require.False(t, page.Complete)

	// closed: the root is the root of the list, and every page says the judged count and the accumulator
	_, err = v.l.Verdicts().Complete(0)
	require.NoError(t, err)
	page, err = v.records(0, 0, 1)
	require.NoError(t, err)
	require.True(t, page.Complete)
	require.NotNil(t, page.Root)
	r := v.l.Verdicts().Root(0)
	require.Equal(t, common.Hash(r.Bytes()), *page.Root)
	require.Equal(t, uint64(1), uint64(page.JudgedCount))
	require.Equal(t, v.l.VerdictAcc(), page.VerdictAcc)
	require.Equal(t, uint64(205), uint64(page.Number))
}

func TestStageBRoots(t *testing.T) {
	v := apiView(t, 205)
	out := v.roots(0, 10)
	require.Empty(t, out.Roots, "no list is closed")
	require.NotNil(t, out.Roots)
	var want []common.Hash
	for term := uint64(0); term < 3; term++ {
		settle(t, v, term, 2+term)
		_, err := v.l.Verdicts().Complete(term)
		require.NoError(t, err)
		r := v.l.Verdicts().Root(term)
		want = append(want, common.Hash(r.Bytes()))
	}
	settle(t, v, 3, 1) // not closed: no root yet
	out = v.roots(0, 10)
	require.Equal(t, want, out.Roots)
	require.Equal(t, uint64(3), uint64(out.JudgedCount))
	require.Equal(t, v.l.VerdictAcc(), out.VerdictAcc)
	require.Equal(t, want[1:], v.roots(1, 10).Roots)
	require.Equal(t, want[1:2], v.roots(1, 1).Roots)
	require.Equal(t, uint64(1), uint64(v.roots(1, 1).From))
	require.Empty(t, v.roots(3, 10).Roots, "the term 3 is not closed")
	require.Empty(t, v.roots(^uint64(0), 10).Roots)
	require.Empty(t, v.roots(0, 0).Roots)
}

func TestStageBKnownRoot(t *testing.T) {
	v := apiView(t, 5)
	ok, err := v.l.IsKnownRoot(v.l.Root())
	require.NoError(t, err)
	require.True(t, ok, "the root of the genesis is sealed")
	ok, err = v.l.IsKnownRoot(common.BigToHash(big.NewInt(12345)))
	require.NoError(t, err)
	require.False(t, ok)
	_, err = v.l.IsKnownRoot(common.HexToHash("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"))
	require.Error(t, err, "a word above the field is not a root")
	require.True(t, errors.Is(err, ledger.ErrInput))
}

func TestStageBBounds(t *testing.T) {
	api := &API{}
	_, err := api.GetVerdictRecords(0, 0, StageBMaxPage+1, nil)
	require.Equal(t, errBigPage, err)
	_, err = api.GetVerdictRecords(stageb.MaxTerms, 0, 1, nil)
	require.Equal(t, errBadTerm, err)
	_, err = api.GetVerdictRoots(0, StageBMaxPage+1, nil)
	require.Equal(t, errBigPage, err)
	// the bound is checked before the chain is touched (a nil API would panic otherwise)
	_ = rpc.LatestBlockNumber
}

// A chain which is not stage B has no stage B state to read: every method says so, and none panics for the lack of a ledger.
func TestStageBReaderOnAChainWhichIsNotStageB(t *testing.T) {
	chain, engine := newBlockChain(1)
	api := &API{chain: chain, tendermint: engine}
	_, err := api.GetStageB(nil)
	require.Equal(t, errNotStageB, err)
	_, err = api.GetGenesisNotes()
	require.Equal(t, errNotStageB, err)
	_, err = api.IsKnownNoteRoot(common.Hash{}, nil)
	require.Equal(t, errNotStageB, err)
	_, err = api.GetVerdictRecords(0, 0, 1, nil)
	require.Equal(t, errNotStageB, err)
	_, err = api.GetVerdictRoots(0, 1, nil)
	require.Equal(t, errNotStageB, err)
}

// The wallet is a program of its own module (it cannot import the node) and reads these answers by name: this is what the node answers,
// as JSON, for one state, and the wallet's test (circuit/wallet, TestRPCShapesAreTheNodes) reads the same file with its own types. A change
// of a field name or of a format here changes the file, and the file is checked in: the wallet's test then fails until the wallet follows.
// ZBFT_UPDATE_GOLDEN=1 writes the file.
func TestStageBWalletGolden(t *testing.T) {
	v := apiView(t, 150)
	for term := uint64(0); term < 2; term++ {
		settle(t, v, term, 3+term)
		_, err := v.l.Verdicts().Complete(term)
		require.NoError(t, err)
	}
	records, err := v.records(0, 0, StageBMaxPage)
	require.NoError(t, err)
	golden := map[string]interface{}{
		"info":    v.info(),
		"genesis": &StageBGenesisNotes{StageBBlock: v.block(), Notes: v.l.GenesisNotes()},
		"records": records,
		"roots":   v.roots(0, StageBMaxPage),
	}
	got, err := json.MarshalIndent(golden, "", " ")
	require.NoError(t, err)
	got = append(got, '\n')
	const path = "../stageb/testdata/wallet_rpc_golden.json"
	if os.Getenv("ZBFT_UPDATE_GOLDEN") != "" {
		require.NoError(t, os.WriteFile(path, got, 0o644))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got), "the answers of the node changed: the wallet reads them (ZBFT_UPDATE_GOLDEN=1 to write the file, then run the wallet's tests)")
}
