package ledger

import (
	"errors"
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

func requireIs(t *testing.T, err, target error, msg ...interface{}) {
	t.Helper()
	require.True(t, errors.Is(err, target), "got %v, want %v %v", err, target, msg)
}

type memState struct {
	storage map[common.Hash]common.Hash
	nonce   uint64
}

func newMem() *memState { return &memState{storage: map[common.Hash]common.Hash{}} }

func (m *memState) GetState(_ common.Address, k common.Hash) common.Hash { return m.storage[k] }
func (m *memState) SetState(_ common.Address, k, v common.Hash) {
	if v == (common.Hash{}) {
		delete(m.storage, k)
		return
	}
	m.storage[k] = v
}
func (m *memState) GetNonce(common.Address) uint64      { return m.nonce }
func (m *memState) SetNonce(_ common.Address, n uint64) { m.nonce = n }

func (m *memState) dump() map[common.Hash]common.Hash {
	out := map[common.Hash]common.Hash{{}: common.BigToHash(new(big.Int).SetUint64(m.nonce))}
	for k, v := range m.storage {
		out[k] = v
	}
	return out
}

// fakeV records the public inputs it is given and says yes or the error it is told to.
type fakeV struct {
	fail error
	last []*big.Int
	n    int
}

func (f *fakeV) take(in interface{ Vector() ([]*big.Int, error) }) error {
	f.n++
	v, err := in.Vector()
	if err != nil {
		return err
	}
	f.last = v
	return f.fail
}
func (f *fakeV) VerifyRegister(p *stageb.Proof, in *stageb.RegisterInputs) error { return f.take(in) }
func (f *fakeV) VerifyDeposit(p *stageb.Proof, in *stageb.DepositInputs) error   { return f.take(in) }
func (f *fakeV) VerifyExit(p *stageb.Proof, in *stageb.ExitInputs) error         { return f.take(in) }
func (f *fakeV) VerifyBond(p *stageb.Proof, in *stageb.BondInputs) error         { return f.take(in) }
func (f *fakeV) VerifyUnshield(p *stageb.Proof, in *stageb.UnshieldInputs) error { return f.take(in) }

var chainID = big.NewInt(1337)

func eh(e fr.Element) common.Hash  { return common.Hash(e.Bytes()) }
func num(n uint64) common.Hash     { var e fr.Element; e.SetUint64(n); return eh(e) }
func bigOf(h common.Hash) *big.Int { return new(big.Int).SetBytes(h[:]) }

// the chain of the tests: terms of 100 blocks, the registration of a term closes 20 blocks before it, a fee of 10, a seat of 1000
func testConfig(t *testing.T) (*params.ZBFTConfig, []byte) {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5}
	p := staking.ParamsOf(chainID, z)
	for i := 0; i < 7; i++ {
		n := params.ZBFTStageBNote{Commit: num(uint64(100 + i)).Bytes()}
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
		z.StageB.Notes = append(z.StageB.Notes, n)
	}
	return z, nil
}

type env struct {
	t  *testing.T
	db *memState
	p  *staking.Params
	v  *fakeV
	l  *Ledger
}

func newEnv(t *testing.T) *env {
	z, _ := testConfig(t)
	p := staking.ParamsOf(chainID, z)
	db := newMem()
	coin, err := InitGenesis(db, p)
	require.NoError(t, err)
	require.Equal(t, int64(7000), coin.Int64())
	v := &fakeV{}
	l, err := New(db, p, v)
	require.NoError(t, err)
	return &env{t, db, p, v, l}
}

var noProof = &stageb.Proof{} // the fake verifier does not read it

// sealed makes the root of the tree one a proof may name (the end of a block) and returns it.
func (e *env) sealed() common.Hash {
	e.l.SealRoots()
	return eh(e.l.tree.Root())
}

func (e *env) key(term uint64, nf, commit common.Hash, relayer common.Address) staking.AnonKey {
	sk, err := crypto.GenerateKey()
	require.NoError(e.t, err)
	bk, err := blst.RandKey()
	require.NoError(e.t, err)
	seal := crypto.PubkeyToAddress(sk.PublicKey)
	bls := bk.PublicKey().Marshal()
	msg := staking.AnonKeyMessage(e.p.ChainID, term, seal, bls, nf, commit, relayer)
	sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
	require.NoError(e.t, err)
	return staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}
}

var relayer = common.HexToAddress("0xaaaa")

func TestGenesis(t *testing.T) {
	e := newEnv(t)
	require.Equal(t, uint64(7), e.l.Live())
	require.Equal(t, uint64(7), e.l.Notes())
	require.Equal(t, int64(7000), e.l.Shielded().Int64())
	require.True(t, e.l.tree.IsKnownRoot(e.l.tree.Root()), "the genesis root is sealed")
	require.Equal(t, uint64(4), staking.TermKeyCount(e.db, 0))
	require.Equal(t, uint64(0), staking.TermKeyCount(e.db, 1))
	for _, k := range staking.TermKeys(e.db, 0) {
		require.Equal(t, common.Address{}, k.Staker)
	}
	_, err := InitGenesis(e.db, e.p)
	requireIs(t, err, errAlreadyStarted)
	_, err = New(e.db, &staking.Params{}, nil)
	requireIs(t, err, ErrNotStageB)
	// a key whose proof is for another commitment is refused at the genesis
	z, _ := testConfig(t)
	z.StageB.Notes[0].Commit, z.StageB.Notes[1].Commit = z.StageB.Notes[1].Commit, z.StageB.Notes[0].Commit
	_, err = InitGenesis(newMem(), staking.ParamsOf(chainID, z))
	require.Error(t, err)
}

func TestDeposit(t *testing.T) {
	e := newEnv(t)
	origin := common.HexToAddress("0xbeef")
	commit := num(555)
	res, err := e.l.Deposit(&DepositArgs{Commit: commit, Proof: noProof}, big.NewInt(1000), origin, 3, 1, 10)
	require.NoError(t, err)
	rho := stageb.DepositRho(origin, 3, 1)
	want := []*big.Int{bigOf(commit), bigOf(eh(rho)), big.NewInt(1000), big.NewInt(0)}
	require.Equal(t, want, e.v.last, "the inputs of the proof: commit, rho from the origin, nonce and index, the seat size, the term of the block")
	require.Equal(t, []Leaf{{Index: 7, Commit: commit}}, res.Leaves)
	require.Empty(t, res.Payouts)
	require.Equal(t, uint64(8), e.l.Live())
	require.Equal(t, int64(8000), e.l.Shielded().Int64())
	require.Equal(t, uint64(8), e.l.Notes())

	// born is the term of the block
	_, err = e.l.Deposit(&DepositArgs{Commit: num(556), Proof: noProof}, big.NewInt(1000), origin, 3, 2, 150)
	require.NoError(t, err)
	require.Equal(t, int64(1), e.v.last[3].Int64())
	require.Equal(t, bigOf(eh(stageb.DepositRho(origin, 3, 2))), e.v.last[1])
}

func TestDepositRefusals(t *testing.T) {
	origin := common.HexToAddress("0xbeef")
	for name, tc := range map[string]struct {
		do   func(e *env) error
		want error
	}{
		"half a seat": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(500), origin, 1, 0, 10)
			return err
		}, ErrValue},
		"two seats": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(2000), origin, 1, 0, 10)
			return err
		}, ErrValue},
		"no value": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, nil, origin, 1, 0, 10)
			return err
		}, ErrValue},
		"in the margin": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 76)
			return err
		}, ErrMargin},
		"the first block of the margin": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 76)
			return err
		}, ErrMargin},
		"full": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 10)
			return err
		}, ErrFull},
		"not canonical": {func(e *env) error {
			_, err := e.l.Deposit(&DepositArgs{Commit: common.HexToHash("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 10)
			return err
		}, ErrInput},
		"a bad proof": {func(e *env) error {
			e.v.fail = errors.New("no")
			_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 10)
			return err
		}, ErrProof},
	} {
		e := newEnv(t)
		if name == "full" {
			e.l.cnt.SetLive(stageb.MaxKeys)
		}
		before := e.db.dump()
		err := tc.do(e)
		requireIs(t, err, tc.want, name)
		require.Equal(t, before, e.db.dump(), "%s: a refused deposit changes nothing", name)
	}
	// the last block before the margin
	e := newEnv(t)
	_, err := e.l.Deposit(&DepositArgs{Commit: num(1), Proof: noProof}, big.NewInt(1000), origin, 1, 0, 75)
	require.NoError(t, err, "the term closes at 81, the margin is 5: block 75 is the last one")
	_, err = e.l.Deposit(&DepositArgs{Commit: num(2), Proof: noProof}, big.NewInt(1000), origin, 1, 1, 76)
	requireIs(t, err, ErrMargin)
	// the same in the next term
	_, err = e.l.Deposit(&DepositArgs{Commit: num(3), Proof: noProof}, big.NewInt(1000), origin, 1, 2, 101)
	require.NoError(t, err)
}

func (e *env) register(a *RegisterArgs, height uint64) (*Result, error) {
	return e.l.Register(a, relayer, height)
}

func (e *env) regArgs(term uint64, nf, commit common.Hash) *RegisterArgs {
	return &RegisterArgs{Nullifier: nf, NewCommit: commit, Term: term, NoteRoot: e.sealed(), Key: e.key(term, nf, commit, relayer), Proof: noProof}
}

func TestRegister(t *testing.T) {
	e := newEnv(t)
	nf, commit := num(900), num(901)
	a := e.regArgs(1, nf, commit)
	res, err := e.register(a, 50)
	require.NoError(t, err)

	kh, err := stageb.KeyHash(a.Key.Seal, a.Key.BLS)
	require.NoError(t, err)
	dom, _ := stageb.Domain(chainID)
	acc := e.l.verd.Acc()
	want := []*big.Int{bigOf(nf), bigOf(commit), bigOf(eh(kh)), big.NewInt(1), bigOf(a.NoteRoot), bigOf(eh(acc)), big.NewInt(0), bigOf(eh(dom)),
		big.NewInt(800), big.NewInt(10), new(big.Int).SetBytes(relayer[:])}
	require.Equal(t, want, e.v.last, "the inputs: nullifier, new commit, key hash, term, root, accumulator, judged count, domain, floor, fee, relayer")
	require.Equal(t, []common.Hash{nf}, res.Nullifiers)
	require.Equal(t, []Leaf{{Index: 7, Commit: commit}}, res.Leaves)
	require.Equal(t, []Payout{{To: relayer, Amount: big.NewInt(10)}}, res.Payouts)
	require.Equal(t, int64(6990), e.l.Shielded().Int64())
	require.Equal(t, uint64(7), e.l.Live(), "a registration does not change L")
	require.True(t, e.l.tree.Spent(bigFr(nf)))
	got, ok := staking.SealOwner(e.db, a.Key.Seal)
	require.True(t, ok)
	require.Equal(t, uint64(1), got.Term)
	require.Equal(t, common.Address{}, got.Staker)

	// the same registration again: the nullifier is spent (checked before the key)
	b := e.regArgs(1, nf, commit)
	_, err = e.register(b, 50)
	requireIs(t, err, ErrNullifier)
}

func bigFr(h common.Hash) fr.Element { e, _ := stageb.ElementFromBytes(h[:]); return e }

func TestRegisterRefusals(t *testing.T) {
	nf, commit := num(900), num(901)
	for name, tc := range map[string]struct {
		do   func(e *env) error
		want error
	}{
		"another term than the open one": {func(e *env) error { _, err := e.register(e.regArgs(2, nf, commit), 50); return err }, ErrTerm},
		"the term which is over":         {func(e *env) error { _, err := e.register(e.regArgs(0, nf, commit), 50); return err }, ErrTerm},
		"the window closed":              {func(e *env) error { _, err := e.register(e.regArgs(1, nf, commit), 81); return err }, ErrTerm},
		"the verdicts of the term before are not out": {func(e *env) error {
			_, err := e.register(e.regArgs(2, nf, commit), 150)
			return err
		}, ErrNotJudged},
		"a root which is not sealed": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			_, _, _ = e.l.tree.Append(bigFr(num(77))) // a note of this block: its root is not in the ring
			a.NoteRoot = eh(e.l.tree.Root())
			_, err := e.register(a, 50)
			return err
		}, ErrRoot},
		"a root which was never": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.NoteRoot = num(1)
			_, err := e.register(a, 50)
			return err
		}, ErrRoot},
		"a nullifier above the modulus": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.Nullifier = common.HexToHash("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
			_, err := e.register(a, 50)
			return err
		}, ErrInput},
		"a bad proof": {func(e *env) error {
			e.v.fail = errors.New("no")
			_, err := e.register(e.regArgs(1, nf, commit), 50)
			return err
		}, ErrProof},
		"a key for another nullifier": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.Key = e.key(1, num(5), commit, relayer)
			_, err := e.register(a, 50)
			return err
		}, staking.ErrBadSealSig}, // the signature of the seal key is checked before the proof of possession (it is the cheaper)
		"a key for another relayer": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.Key = e.key(1, nf, commit, common.HexToAddress("0xbbbb"))
			_, err := e.register(a, 50)
			return err
		}, staking.ErrBadSealSig},
		"a seal key of the genesis": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.Key.Seal = staking.TermKeys(e.db, 0)[0].Seal
			_, err := e.register(a, 50)
			return err
		}, staking.ErrSealUsed},
		"the BLS key of the genesis": {func(e *env) error {
			a := e.regArgs(1, nf, commit)
			a.Key.BLS = staking.TermKeys(e.db, 0)[0].BLS
			_, err := e.register(a, 50)
			return err
		}, staking.ErrKeyUsed},
		"the fee is not in the notes": {func(e *env) error {
			e.l.cnt.SubShielded(e.l.Shielded())
			_, err := e.register(e.regArgs(1, nf, commit), 50)
			return err
		}, ErrTurnstile},
	} {
		e := newEnv(t)
		before := e.db.dump()
		a := tc.do(e)
		requireIs(t, a, tc.want, name)
		if name != "a root which is not sealed" && name != "the fee is not in the notes" {
			require.Equal(t, before, e.db.dump(), "%s: a refused registration changes nothing", name)
		}
	}
}

func TestExit(t *testing.T) {
	e := newEnv(t)
	e.l.cnt.SetLive(8)
	nf, commit := num(300), num(301)
	root := e.sealed()
	res, err := e.l.Exit(&ExitArgs{Nullifier: nf, NewCommit: commit, NoteRoot: root, Proof: noProof}, relayer)
	require.NoError(t, err)
	dom, _ := stageb.Domain(chainID)
	want := []*big.Int{bigOf(nf), bigOf(commit), bigOf(root), bigOf(eh(e.l.verd.Acc())), big.NewInt(0), bigOf(eh(dom)), big.NewInt(10), new(big.Int).SetBytes(relayer[:])}
	require.Equal(t, want, e.v.last)
	require.Equal(t, uint64(7), e.l.Live())
	require.Equal(t, int64(6990), e.l.Shielded().Int64(), "the value stays shielded, the fee leaves")
	require.Equal(t, []Payout{{To: relayer, Amount: big.NewInt(10)}}, res.Payouts)
	require.Equal(t, []Leaf{{Index: 7, Commit: commit}}, res.Leaves)

	// at the least number of seats an exit is refused
	before := e.db.dump()
	_, err = e.l.Exit(&ExitArgs{Nullifier: num(302), NewCommit: num(303), NoteRoot: root, Proof: noProof}, relayer)
	requireIs(t, err, ErrTooFew)
	require.Equal(t, before, e.db.dump())
	_, err = e.l.Exit(&ExitArgs{Nullifier: nf, NewCommit: num(303), NoteRoot: root, Proof: noProof}, relayer)
	requireIs(t, err, ErrTooFew, "the check of the seats comes first")
	e.l.cnt.SetLive(9)
	_, err = e.l.Exit(&ExitArgs{Nullifier: nf, NewCommit: num(303), NoteRoot: root, Proof: noProof}, relayer)
	requireIs(t, err, ErrNullifier)
	_, err = e.l.Exit(&ExitArgs{Nullifier: num(304), NewCommit: num(303), NoteRoot: num(9), Proof: noProof}, relayer)
	requireIs(t, err, ErrRoot)
}

func TestBond(t *testing.T) {
	e := newEnv(t)
	nf, seat, change := num(400), num(401), num(402)
	root := e.sealed()
	res, err := e.l.Bond(&BondArgs{Nullifier: nf, NewSeat: seat, NewChange: change, NoteRoot: root, Proof: noProof}, relayer, 150)
	require.NoError(t, err)
	dom, _ := stageb.Domain(chainID)
	want := []*big.Int{bigOf(nf), bigOf(seat), bigOf(change), bigOf(root), bigOf(eh(dom)), big.NewInt(10), new(big.Int).SetBytes(relayer[:]), big.NewInt(1), big.NewInt(1000)}
	require.Equal(t, want, e.v.last)
	require.Equal(t, uint64(8), e.l.Live())
	require.Equal(t, int64(6990), e.l.Shielded().Int64())
	require.Equal(t, []Leaf{{Index: 7, Commit: seat}, {Index: 8, Commit: change}}, res.Leaves)

	before := e.db.dump()
	_, err = e.l.Bond(&BondArgs{Nullifier: num(410), NewSeat: seat, NewChange: change, NoteRoot: root, Proof: noProof}, relayer, 176)
	requireIs(t, err, ErrMargin, "block 176 of the term 1 (it closes at 181, margin 5)")
	e.l.cnt.SetLive(stageb.MaxKeys)
	_, err = e.l.Bond(&BondArgs{Nullifier: num(410), NewSeat: seat, NewChange: change, NoteRoot: root, Proof: noProof}, relayer, 150)
	requireIs(t, err, ErrFull)
	_ = before
}

func TestUnshield(t *testing.T) {
	e := newEnv(t)
	nf, change := num(500), num(501)
	root := e.sealed()
	to := common.HexToAddress("0xcafe")
	res, err := e.l.Unshield(&UnshieldArgs{Nullifier: nf, NewChange: change, NoteRoot: root, Amount: big.NewInt(300), Address: to, Proof: noProof}, relayer)
	require.NoError(t, err)
	dom, _ := stageb.Domain(chainID)
	want := []*big.Int{bigOf(nf), bigOf(change), bigOf(root), bigOf(eh(dom)), big.NewInt(300), new(big.Int).SetBytes(to[:]), big.NewInt(10), new(big.Int).SetBytes(relayer[:])}
	require.Equal(t, want, e.v.last)
	require.Equal(t, int64(7000-310), e.l.Shielded().Int64())
	require.Equal(t, []Payout{{To: to, Amount: big.NewInt(300)}, {To: relayer, Amount: big.NewInt(10)}}, res.Payouts)
	require.Equal(t, uint64(7), e.l.Live())
}

func TestUnshieldTurnstile(t *testing.T) {
	to := common.HexToAddress("0xcafe")
	e := newEnv(t)
	root := e.sealed()
	un := func(nf uint64, amount *big.Int, addr common.Address) error {
		_, err := e.l.Unshield(&UnshieldArgs{Nullifier: num(nf), NewChange: num(nf + 1000), NoteRoot: root, Amount: amount, Address: addr, Proof: noProof}, relayer)
		return err
	}
	before := e.db.dump()
	requireIs(t, un(1, big.NewInt(6991), to), ErrTurnstile, "7000 are in, 6991 + the fee of 10 are out of reach")
	requireIs(t, un(1, new(big.Int).Lsh(big.NewInt(1), 96), to), ErrInput, "an amount of 2^96")
	requireIs(t, un(1, big.NewInt(-1), to), ErrInput)
	requireIs(t, un(1, nil, to), ErrInput)
	requireIs(t, un(1, big.NewInt(1), staking.Address), ErrAddress)
	requireIs(t, un(1, new(big.Int).Lsh(big.NewInt(1), 255), to), ErrInput, "a huge amount does not wrap the sum")
	require.Equal(t, before, e.db.dump())
	require.NoError(t, un(2, big.NewInt(6990), to))
	require.Equal(t, int64(0), e.l.Shielded().Int64())
	requireIs(t, un(3, big.NewInt(0), to), ErrTurnstile, "not even the fee is left")
	// an unshield of nothing pays the fee only
	e = newEnv(t)
	root = e.sealed()
	require.NoError(t, un(4, big.NewInt(0), to))
	require.Equal(t, int64(6990), e.l.Shielded().Int64())
}

// The coin the notes took in is what they pay out and what is shielded: after any run of operations nothing was paid which was not put in.
func TestShieldedAccounting(t *testing.T) {
	e := newEnv(t)
	to := common.HexToAddress("0xcafe")
	origin := common.HexToAddress("0xbeef")
	in, out := big.NewInt(7000), new(big.Int)
	pay := func(r *Result) {
		for _, p := range r.Payouts {
			out.Add(out, p.Amount)
		}
	}
	root := e.sealed()
	for i := uint64(0); i < 30; i++ {
		var r *Result
		var err error
		switch i % 5 {
		case 0:
			r, err = e.l.Deposit(&DepositArgs{Commit: num(2000 + i), Proof: noProof}, big.NewInt(1000), origin, i, 0, 10)
			if err == nil {
				in.Add(in, big.NewInt(1000))
			}
		case 1:
			r, err = e.l.Bond(&BondArgs{Nullifier: num(3000 + i), NewSeat: num(4000 + i), NewChange: num(5000 + i), NoteRoot: root, Proof: noProof}, relayer, 10)
		case 2:
			r, err = e.l.Exit(&ExitArgs{Nullifier: num(3000 + i), NewCommit: num(4000 + i), NoteRoot: root, Proof: noProof}, relayer)
		case 3:
			r, err = e.l.Unshield(&UnshieldArgs{Nullifier: num(3000 + i), NewChange: num(4000 + i), NoteRoot: root, Amount: big.NewInt(int64(100 + i)), Address: to, Proof: noProof}, relayer)
		case 4:
			e.l.SealRoots()
			r, err = e.register(&RegisterArgs{Nullifier: num(3000 + i), NewCommit: num(4000 + i), Term: 1, NoteRoot: eh(e.l.tree.Root()), Key: e.key(1, num(3000+i), num(4000+i), relayer), Proof: noProof}, 10)
			root = eh(e.l.tree.Root())
		}
		if err == nil {
			pay(r)
		}
		require.Equal(t, 0, new(big.Int).Sub(in, out).Cmp(e.l.Shielded()), "step %d: the coin in, less the coin out, is what is shielded", i)
	}
	require.True(t, out.Sign() > 0)
}

func TestFuzzDecodersNeverPanic(t *testing.T) {
	for n := 0; n < 700; n++ {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(n*31 + i*7)
		}
		DecodeDeposit(b)
		DecodeRegister(b)
		DecodeExit(b)
		DecodeBond(b)
		DecodeUnshield(b)
	}
	for _, f := range []func([]byte) error{
		func(b []byte) error { _, err := DecodeDeposit(b); return err }, func(b []byte) error { _, err := DecodeRegister(b); return err },
		func(b []byte) error { _, err := DecodeExit(b); return err }, func(b []byte) error { _, err := DecodeBond(b); return err },
		func(b []byte) error { _, err := DecodeUnshield(b); return err },
	} {
		for _, n := range []int{0, 1, 31, 32, 255, 256, 257, 10000} {
			err := f(make([]byte, n))
			if n != DepositSize && n != RegisterSize && n != ExitSize && n != BondSize && n != UnshieldSize {
				requireIs(t, err, ErrInput)
			}
		}
	}
}

// Screen is the state check which costs no pairing: a spent nullifier and a root the tree does not know, and nothing else. It refuses only what
// the operation itself refuses before its proof, and lets a calldata which does not decode go to the operation.
func TestScreen(t *testing.T) {
	e := newEnv(t)
	nf, commit := num(900), num(901)
	_, err := e.register(e.regArgs(1, nf, commit), 50)
	require.NoError(t, err)

	unshield := func(nullifier, root common.Hash) []byte {
		body := append(append([]byte{}, nullifier[:]...), num(5).Bytes()...)
		body = append(body, root[:]...)
		body = append(body, common.BigToHash(big.NewInt(1)).Bytes()...)
		body = append(body, make([]byte, 20+256)...)
		return body
	}
	root := e.sealed()
	requireIs(t, e.l.Screen(OpUnshield, unshield(nf, root)), ErrNullifier)
	requireIs(t, e.l.Screen(OpUnshield, unshield(num(902), num(12345))), ErrRoot)
	require.NoError(t, e.l.Screen(OpUnshield, unshield(num(902), root)), "a fresh nullifier on a known root")
	require.NoError(t, e.l.Screen(OpUnshield, []byte{1, 2, 3}), "a calldata which does not decode is the operation's to refuse")
	require.NoError(t, e.l.Screen(OpDeposit, unshield(nf, root)), "a deposit has no proof to screen")
	require.NoError(t, e.l.Screen(0x99, nil))
}
