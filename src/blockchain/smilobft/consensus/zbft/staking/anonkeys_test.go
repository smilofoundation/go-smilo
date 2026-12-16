package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

var stageBParams = &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 10, TermLength: 100,
	TermFreeze: 20, EpochPeriod: 10, StageB: true}

// dump copies the state (the storage and the nonce) to compare it later.
func dump(m *memState) map[common.Hash]common.Hash {
	out := map[common.Hash]common.Hash{common.Hash{}: common.BigToHash(new(big.Int).SetUint64(m.nonce))}
	for k, v := range m.storage {
		out[k] = v
	}
	return out
}

// newAnonKey makes the keys and the two proofs of a stage B key for a registration.
func newAnonKey(t *testing.T, p *Params, term uint64, nf, commit common.Hash, relayer common.Address) AnonKey {
	t.Helper()
	sk, err := crypto.GenerateKey()
	require.NoError(t, err)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := crypto.PubkeyToAddress(sk.PublicKey)
	bls := bk.PublicKey().Marshal()
	msg := AnonKeyMessage(p.ChainID, term, seal, bls, nf, commit, relayer)
	sig, err := crypto.Sign(crypto.Keccak256(msg), sk)
	require.NoError(t, err)
	return AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}
}

func TestRegisterAnonKey(t *testing.T) {
	db := newMem()
	nf, commit, relayer := common.BigToHash(big.NewInt(5)), common.BigToHash(big.NewInt(6)), common.HexToAddress("0xaa")
	k := newAnonKey(t, stageBParams, 1, nf, commit, relayer)
	require.NoError(t, RegisterAnonKey(db, stageBParams, 1, nf, commit, relayer, k))

	// the key is in the tables the committee reads, with no staker
	got, ok := SealOwner(db, k.Seal)
	require.True(t, ok)
	require.Equal(t, common.Address{}, got.Staker)
	require.Equal(t, uint64(1), got.Term)
	require.Equal(t, k.BLS, got.BLS)
	require.Equal(t, uint64(1), TermKeyCount(db, 1))
	require.Equal(t, []TermKey{got}, TermKeys(db, 1))
	_, last := LastKeyTerm(db, common.Address{})
	require.False(t, last, "the tables about a staker are not written")
	require.Zero(t, stakerTermCount(db, common.Address{}, 1))

	// a key is registered once: the seal address, and the BLS key under another seal address (the table of used keys has a mark)
	requireIs(t, RegisterAnonKey(db, stageBParams, 1, nf, commit, relayer, k), ErrSealUsed)
	sk, _ := crypto.GenerateKey()
	other := AnonKey{Seal: crypto.PubkeyToAddress(sk.PublicKey), BLS: k.BLS}
	msg := AnonKeyMessage(stageBParams.ChainID, 1, other.Seal, other.BLS, nf, commit, relayer)
	other.SealSig, _ = crypto.Sign(crypto.Keccak256(msg), sk)
	other.POP = k.POP
	requireIs(t, RegisterAnonKey(db, stageBParams, 1, nf, commit, relayer, other), ErrKeyUsed)
	require.Equal(t, uint64(1), TermKeyCount(db, 1))
}

func TestRegisterAnonKeyRefusals(t *testing.T) {
	nf, commit, relayer := common.BigToHash(big.NewInt(5)), common.BigToHash(big.NewInt(6)), common.HexToAddress("0xaa")
	for name, tc := range map[string]struct {
		change func(k *AnonKey)
		args   func() (uint64, common.Hash, common.Hash, common.Address)
		want   error
	}{
		"a short key":       {change: func(k *AnonKey) { k.BLS = k.BLS[:47] }, want: ErrBadPOP},
		"a short proof":     {change: func(k *AnonKey) { k.POP = k.POP[:95] }, want: ErrBadPOP},
		"a short signature": {change: func(k *AnonKey) { k.SealSig = k.SealSig[:64] }, want: ErrBadPOP},
		"the zero seal":     {change: func(k *AnonKey) { k.Seal = common.Address{} }, want: ErrSealUsed},
		"a signature of another key": {change: func(k *AnonKey) {
			sk, _ := crypto.GenerateKey()
			k.SealSig, _ = crypto.Sign(crypto.Keccak256(AnonKeyMessage(stageBParams.ChainID, 1, k.Seal, k.BLS, nf, commit, relayer)), sk)
		}, want: ErrBadSealSig},
		"another term": {args: func() (uint64, common.Hash, common.Hash, common.Address) { return 2, nf, commit, relayer }, want: ErrBadSealSig},
		"another nullifier (a copy of a pending registration with a note of its own)": {
			args: func() (uint64, common.Hash, common.Hash, common.Address) {
				return 1, common.BigToHash(big.NewInt(9)), commit, relayer
			}, want: ErrBadSealSig},
		"another commitment": {args: func() (uint64, common.Hash, common.Hash, common.Address) {
			return 1, nf, common.BigToHash(big.NewInt(9)), relayer
		}, want: ErrBadSealSig},
		"another relayer": {args: func() (uint64, common.Hash, common.Hash, common.Address) {
			return 1, nf, commit, common.HexToAddress("0xbb")
		}, want: ErrBadSealSig},
		// the signature of the seal key is checked first (it is cheaper than the pairing): a message which changed fails there; the proof of
		// possession is refused when the signature holds
		"a proof of possession of another key": {change: func(k *AnonKey) {
			other, _ := blst.RandKey()
			k.POP = other.POPProof(AnonKeyMessage(stageBParams.ChainID, 1, k.Seal, k.BLS, nf, commit, relayer)).Marshal()
		}, want: ErrBadPOP},
	} {
		db := newMem()
		k := newAnonKey(t, stageBParams, 1, nf, commit, relayer)
		if tc.change != nil {
			tc.change(&k)
		}
		term, n, c, r := uint64(1), nf, commit, relayer
		if tc.args != nil {
			term, n, c, r = tc.args()
		}
		before := dump(db)
		err := RegisterAnonKey(db, stageBParams, term, n, c, r, k)
		requireIs(t, err, tc.want)
		require.Equal(t, before, dump(db), "%s: a refused key writes nothing", name)
	}
	// a stage A chain has no such key
	require.Error(t, RegisterAnonKey(newMem(), termParams, 1, nf, commit, relayer, newAnonKey(t, termParams, 1, nf, commit, relayer)))
}

func TestGenesisAnonKey(t *testing.T) {
	db := newMem()
	commit := common.BigToHash(big.NewInt(77))
	k := newAnonKey(t, stageBParams, 0, common.Hash{}, commit, common.Address{})
	k.SealSig = nil
	require.NoError(t, InitGenesisAnonKey(db, stageBParams, commit, k))
	got, ok := SealOwner(db, k.Seal)
	require.True(t, ok)
	require.Equal(t, uint64(0), got.Term)
	require.Equal(t, common.Address{}, got.Staker)
	require.Equal(t, uint64(1), TermKeyCount(db, 0))
	requireIs(t, InitGenesisAnonKey(db, stageBParams, common.BigToHash(big.NewInt(78)), k), ErrSealUsed)
	bad := newAnonKey(t, stageBParams, 0, common.Hash{}, commit, common.Address{})
	requireIs(t, InitGenesisAnonKey(newMem(), stageBParams, common.BigToHash(big.NewInt(79)), bad), ErrBadPOP)
}

func TestRegistrationWindow(t *testing.T) {
	db := newMem()
	p := stageBParams
	require.NoError(t, RegistrationWindow(db, p, 1, 50))
	requireIs(t, RegistrationWindow(db, p, 2, 50), ErrTermNotNext)
	requireIs(t, RegistrationWindow(db, p, 0, 50), ErrTermNotNext)
	require.NoError(t, RegistrationWindow(db, p, 1, 80))
	requireIs(t, RegistrationWindow(db, p, 1, 81), ErrTermClosed)
	requireIs(t, RegistrationWindow(db, &Params{}, 1, 50), ErrTermLength)
}

// Nothing of a stage B chain is pruned, measured or settled by address, and the zero staker is never jailed (it is the staker of every
// key of the stage).
func TestStageBKeysAreKeptAndNotJailed(t *testing.T) {
	db := newMem()
	k := newAnonKey(t, stageBParams, 1, common.Hash{1}, common.Hash{2}, common.Address{3})
	require.NoError(t, RegisterAnonKey(db, stageBParams, 1, common.Hash{1}, common.Hash{2}, common.Address{3}, k))
	before := dump(db)
	for h := uint64(1); h < 1000; h += 7 {
		PruneKeys(db, stageBParams, h)
	}
	require.Equal(t, before, dump(db), "no pruning: the settlement of 8b2 builds the verdict lists from the keys")
	_, ok := SealOwner(db, k.Seal)
	require.True(t, ok)
	require.False(t, stageBParams.MeasureOn())
	Eject(db, common.Address{}, 100)
	require.False(t, Jailed(db, common.Address{}, 1), "the zero staker is not jailed")
}

// The proofs of possession which verified are kept, by (key, proof, message) and nothing else: a failure is not kept, a proof of the
// same key for another message is a miss, and the cache is bounded.
func TestPOPCache(t *testing.T) {
	bk, err := blst.RandKey()
	require.NoError(t, err)
	bls := bk.PublicKey().Marshal()
	msg := []byte("a message of a registration")
	pop := bk.POPProof(msg).Marshal()
	require.False(t, popVerified(bls, pop, msg))
	popRemember(bls, pop, msg)
	require.True(t, popVerified(bls, pop, msg))
	require.False(t, popVerified(bls, pop, []byte("another message")), "the message is part of the key")
	require.False(t, popVerified(bls, append([]byte{1}, pop[1:]...), msg), "so is the proof")
	other, err := blst.RandKey()
	require.NoError(t, err)
	require.False(t, popVerified(other.PublicKey().Marshal(), pop, msg), "and the key")
	// the lengths are in the hash: moving a byte between two fields is another key
	require.NotEqual(t, popKey([]byte{1, 2}, []byte{3}, nil), popKey([]byte{1}, []byte{2, 3}, nil))

	// a check which fails leaves nothing behind
	db := newMem()
	k := newAnonKey(t, stageBParams, 1, common.BigToHash(big.NewInt(51)), common.BigToHash(big.NewInt(52)), common.Address{1})
	bad := k
	bad.POP = append([]byte(nil), k.POP...)
	bad.POP[5] ^= 0xff
	msgOf := AnonKeyMessage(stageBParams.ChainID, 1, k.Seal, k.BLS, common.BigToHash(big.NewInt(51)), common.BigToHash(big.NewInt(52)), common.Address{1})
	require.Error(t, checkAnonKey(db, stageBParams, 1, common.BigToHash(big.NewInt(51)), common.BigToHash(big.NewInt(52)), common.Address{1}, bad, true))
	require.False(t, popVerified(bad.BLS, bad.POP, msgOf))
	require.NoError(t, checkAnonKey(db, stageBParams, 1, common.BigToHash(big.NewInt(51)), common.BigToHash(big.NewInt(52)), common.Address{1}, k, true))
	require.True(t, popVerified(k.BLS, k.POP, msgOf))

	// bounded
	popMu.Lock()
	for i := range popCache {
		delete(popCache, i)
	}
	popMu.Unlock()
	for i := 0; i < popCacheSize+10; i++ {
		popRemember(bls, pop, []byte{byte(i), byte(i >> 8), byte(i >> 16)})
	}
	popMu.Lock()
	n := len(popCache)
	popMu.Unlock()
	require.LessOrEqual(t, n, popCacheSize)
	require.Greater(t, n, popCacheSize/2)
}
