package ledger

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The scenario of the wallet (circuit module, wallet/vectors; testdata/wallet_scenario.json, or the file of the environment variable
// ZBFT_WALLET_SCENARIO, which CI regenerates: a proof is random, so a new file has other bytes): a chain, and the five operations of a
// holder as the wallet built them with real proofs. The wallet is its own implementation of the hashes, the trees and the witnesses (the
// circuit module cannot import the node): here the node replays it through the real ledger with the real verifier, so every root,
// nullifier, leaf and proof the wallet made is checked against what the node computes.

type scenarioStep struct {
	Name     string
	Op       int
	Body     string
	Prepared *struct {
		Nullifier, NewCommit, NoteRoot, Relayer, Proof string
		Term                                           uint64
	}
	Relayer    string
	Origin     string
	Nonce      uint64
	Index      uint64
	Amount     string
	To         string
	RootBefore string
	Count      uint64
	Leaves     []string
	Nullifier  string
	Live       uint64
}

type scenario struct {
	ChainID    uint64
	Domain     string
	SeatSize   string
	RelayFee   string
	FloorBps   uint64
	TermLength uint64
	Term       uint64
	Keys       []string
	NewKeyHash string
	Chain      struct {
		VerdictAcc string
		Notes      []string
		Lists      [][]struct {
			KeyHash string
			Reward  string
			Rate    uint64
		}
	}
	Steps []scenarioStep
}

func loadScenario(t *testing.T) *scenario {
	path := os.Getenv("ZBFT_WALLET_SCENARIO")
	if path == "" {
		path = "../testdata/wallet_scenario.json"
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var s scenario
	require.NoError(t, json.Unmarshal(raw, &s))
	return &s
}

func hx(t testing.TB, s string) []byte {
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	require.NoError(t, err)
	return b
}

// walletKey is the term key of testdata/wallet_key.json (a test key: its secrets are public).
func walletKey(t *testing.T) (seal common.Address, sealKey string, bls []byte, blsKey []byte, kh common.Hash) {
	raw, err := os.ReadFile("../testdata/wallet_key.json")
	require.NoError(t, err)
	var k struct {
		Seal    common.Address
		SealKey string
		BLS     string
		BLSKey  string
		KeyHash common.Hash
	}
	require.NoError(t, json.Unmarshal(raw, &k))
	return k.Seal, k.SealKey, hx(t, k.BLS), hx(t, k.BLSKey), k.KeyHash
}

// scenarioLedger is the ledger of the scenario: the genesis notes, the verdict lists and the real keys.
func scenarioLedger(t *testing.T, s *scenario) (*Ledger, *staking.Params) {
	require.Len(t, s.Keys, 5)
	var vks [5]*stageb.VerifyingKey
	for i, k := range s.Keys {
		vk, err := stageb.ParseVerifyingKey(hx(t, k))
		require.NoError(t, err)
		vks[i] = vk
	}
	keys, err := stageb.NewKeys(vks[0], vks[1], vks[2], vks[3], vks[4])
	require.NoError(t, err)

	size, _ := new(big.Int).SetString(s.SeatSize, 10)
	fee, _ := new(big.Int).SetString(s.RelayFee, 10)
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: s.TermLength, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: size, RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: fee, SeatFloorBps: s.FloorBps, RegMargin: 5}
	for _, n := range s.Chain.Notes {
		z.StageB.Notes = append(z.StageB.Notes, params.ZBFTStageBNote{Commit: hx(t, n)})
	}
	p := staking.ParamsOf(new(big.Int).SetUint64(s.ChainID), z)
	db := newMem()
	_, err = InitGenesis(db, p)
	require.NoError(t, err)
	l, err := New(db, p, keys)
	require.NoError(t, err)

	// the verdict lists, as the settlement writes them
	for term, list := range s.Chain.Lists {
		for _, r := range list {
			kh, err := stageb.ElementFromBytes(hx(t, r.KeyHash))
			require.NoError(t, err)
			reward, ok := new(big.Int).SetString(r.Reward, 10)
			require.True(t, ok)
			_, err = l.verd.AddRecord(uint64(term), kh, reward, r.Rate)
			require.NoError(t, err)
		}
		_, err := l.verd.Complete(uint64(term))
		require.NoError(t, err)
	}
	l.SealRoots()
	return l, p
}

// The wallet rebuilt the domain, the accumulator and the root of the tree from the data of the chain, and every operation it proved is
// accepted by the ledger: the verifier checks the proof against the public inputs the NODE builds from its state (the domain, the
// accumulator, the judged count, the seat floor, the fee, the term, the relayer and the root), and the leaves and nullifiers are the ones
// the wallet announced.
func TestWalletScenarioIsAcceptedByTheLedger(t *testing.T) {
	s := loadScenario(t)
	l, p := scenarioLedger(t, s)

	require.Equal(t, "0x"+hex.EncodeToString(eh(l.domain).Bytes()), s.Domain, "the domain h(11, chain id)")
	require.Equal(t, s.Chain.VerdictAcc, "0x"+hex.EncodeToString(eh(l.verd.Acc()).Bytes()), "the accumulator the wallet made from the lists")
	require.Equal(t, uint64(len(s.Chain.Lists)), l.verd.JudgedCount())

	// the height: in the term of the scenario, open for new notes and for the registration of the next term
	var height uint64
	for h := p.TermStart(s.Term); p.TermOf(h) == s.Term; h++ {
		if !l.closedForNewNotes(h) {
			height = h
			break
		}
	}
	require.NotZero(t, height)
	require.Equal(t, s.Term, p.TermOf(height))

	seal, sealKeyHex, bls, blsKey, kh := walletKey(t)
	_ = kh
	steps := map[string]bool{}
	for i := range s.Steps {
		st := &s.Steps[i]
		require.Equal(t, st.RootBefore, "0x"+hex.EncodeToString(l.Root().Bytes()), "%s: the root of the tree before the step", st.Name)
		require.Equal(t, st.Count, l.Notes(), "%s: the number of leaves", st.Name)
		relayer := common.BytesToAddress(hx(t, st.Relayer))
		other := common.BigToAddress(new(big.Int).Add(relayer.Big(), big.NewInt(1)))
		body := hx(t, st.Body)
		var res *Result
		var err error
		switch byte(st.Op) {
		case OpDeposit:
			a, derr := DecodeDeposit(body)
			require.NoError(t, derr)
			origin := common.BytesToAddress(hx(t, st.Origin))
			// the rho of the note is the one of the sender, the nonce and the index of the transaction: others do not verify
			_, err = l.Deposit(a, p.SeatSize, origin, st.Nonce+1, st.Index, height)
			requireIs(t, err, ErrProof, "another nonce")
			_, err = l.Deposit(a, p.SeatSize, common.BytesToAddress([]byte{9}), st.Nonce, st.Index, height)
			requireIs(t, err, ErrProof, "another origin")
			_, err = l.Deposit(a, p.SeatSize, origin, st.Nonce, st.Index+1, height)
			requireIs(t, err, ErrProof, "another index")
			res, err = l.Deposit(a, p.SeatSize, origin, st.Nonce, st.Index, height)
		case OpRegister:
			prep := st.Prepared
			require.NotNil(t, prep)
			// the node's tool adds the key and its two proofs: here the same, from the key file
			sk, kerr := crypto.ToECDSA(hx(t, sealKeyHex))
			require.NoError(t, kerr)
			nf, nc := common.HexToHash(prep.Nullifier), common.HexToHash(prep.NewCommit)
			require.Equal(t, relayer, common.HexToAddress(prep.Relayer))
			msg := staking.AnonKeyMessage(p.ChainID, prep.Term, seal, bls, nf, nc, relayer)
			sig, kerr := crypto.Sign(crypto.Keccak256(msg), sk)
			require.NoError(t, kerr)
			bk, kerr := blst.SecretKeyFromBytes(blsKey)
			require.NoError(t, kerr)
			a := &RegisterArgs{Nullifier: nf, NewCommit: nc, Term: prep.Term, NoteRoot: common.HexToHash(prep.NoteRoot),
				Key: staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}}
			a.Proof, kerr = stageb.NewProof(hx(t, prep.Proof))
			require.NoError(t, kerr)
			// the registration is for one relayer: a copy of the transaction by another sender does not verify (its key proofs are over
			// the relayer, so the proof of the circuit is not even reached with the same key proofs: it fails on the key)
			_, err = l.Register(a, other, height)
			require.Error(t, err)
			res, err = l.Register(a, relayer, height)
		case OpExit:
			a, derr := DecodeExit(body)
			require.NoError(t, derr)
			_, err = l.Exit(a, other)
			requireIs(t, err, ErrProof, "another relayer")
			res, err = l.Exit(a, relayer)
		case OpBond:
			a, derr := DecodeBond(body)
			require.NoError(t, derr)
			_, err = l.Bond(a, other, height)
			requireIs(t, err, ErrProof, "another relayer")
			res, err = l.Bond(a, relayer, height)
		case OpUnshield:
			a, derr := DecodeUnshield(body)
			require.NoError(t, derr)
			amount, ok := new(big.Int).SetString(st.Amount, 10)
			require.True(t, ok)
			require.Equal(t, amount, a.Amount)
			require.Equal(t, common.BytesToAddress(hx(t, st.To)), a.Address)
			_, err = l.Unshield(a, other)
			requireIs(t, err, ErrProof, "another relayer")
			more := *a
			more.Amount = new(big.Int).Add(a.Amount, big.NewInt(1))
			_, err = l.Unshield(&more, relayer)
			requireIs(t, err, ErrProof, "another amount")
			res, err = l.Unshield(a, relayer)
		default:
			t.Fatalf("operation %#x", st.Op)
		}
		require.NoError(t, err, "%s", st.Name)
		require.Len(t, res.Leaves, len(st.Leaves), "%s: the leaves", st.Name)
		for j, lf := range res.Leaves {
			require.Equal(t, st.Leaves[j], "0x"+hex.EncodeToString(lf.Commit.Bytes()), "%s: leaf %d is the commitment the wallet made", st.Name, j)
		}
		if st.Nullifier != "" {
			require.Len(t, res.Nullifiers, 1)
			require.Equal(t, st.Nullifier, "0x"+hex.EncodeToString(res.Nullifiers[0].Bytes()), "%s: the nullifier", st.Name)
			// the nullifier is spent: the same operation again is a double spend
			nf, nerr := stageb.ElementFromBytes(res.Nullifiers[0].Bytes())
			require.NoError(t, nerr)
			require.True(t, l.tree.Spent(nf), "%s: the nullifier is spent", st.Name)
		}
		require.Equal(t, st.Live, l.Live(), "%s: the live seats", st.Name)
		l.SealRoots()
		steps[st.Name] = true
	}
	require.Equal(t, map[string]bool{"deposit": true, "register": true, "exit": true, "bond": true, "unshield": true}, steps)
}
