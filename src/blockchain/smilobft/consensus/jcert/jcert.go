// Package jcert makes and checks the certificates of the chained engines which have the header of Jolteon (jolteon and
// chainedhotstuff): the QC of a block and the TC of a round.
//
// Without BLS keys in the genesis a certificate is a list of ECDSA signatures, as before, and every function does what the
// engines did before. With them (the key "bls-keys" of the genesis section of the engine) a QC is one BLS aggregate and a
// bitmap over the validators of the genesis, and a TC is one aggregate and a bitmap for each round of the highest QC which
// its timeouts name. A vote or a timeout is then signed with the BLS key, which cannot be recovered to an address: the
// message names its signer, and the signature is checked against the key registered for that validator.
package jcert

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

var (
	// ErrSigner is returned for a vote or a timeout whose signer is not the validator it names, or not a validator.
	ErrSigner = errors.New("a vote or timeout of a signer which is not the validator it names")
	// ErrForm is returned for a certificate of the other form than the chain has.
	ErrForm = errors.New("a certificate of the other form than the chain has")
)

// Certifier makes and checks certificates for the validators of one chain.
type Certifier struct {
	vals    []common.Address // the index space of the bitmaps: the union of the lists of the window
	index   map[common.Address]int
	genesis common.Hash
	quorum  int
	// lists are the lists of the window: a certificate needs a quorum in each (consensus/jvals). One list, vals, for a chain
	// whose validators do not change.
	lists [][]common.Address

	// hashes are what votes and timeouts sign, and the recovery of an ECDSA signature: the domain of the engine of the chain. The
	// default is the one of Jolteon and chained HotStuff (they share it, the BLS label tells them apart); Fast-HotStuff has its own
	// (UseHashes), which an ECDSA chain of it has signed since its release.
	hashes Hashes

	// the BLS form: nil keys is the form with signatures
	keys   []blst.PublicKey
	domain common.Hash
	secret blst.SecretKey // the key of this node, nil when it is not the one registered for it
}

// Hashes are the functions which give what a vote and a timeout sign, and the signer of an ECDSA signature.
type Hashes struct {
	Vote    func(round uint64, hash common.Hash) common.Hash
	Timeout func(genesis common.Hash, round, highQCRound uint64) common.Hash
	Recover func(hash common.Hash, sig []byte) (common.Address, error)
}

// JolteonHashes are the hashes of Jolteon and of chained HotStuff.
var JolteonHashes = Hashes{Vote: types.JolteonVoteHash, Timeout: types.JolteonTimeoutHash, Recover: types.JolteonRecover}

// FastHotStuffHashes are the hashes of Fast-HotStuff: its own tags, so that what is signed for it is not a signature for another
// engine, and what it signed before the BLS certificates is the same.
var FastHotStuffHashes = Hashes{Vote: types.FastHotStuffVoteHash, Timeout: types.FastHotStuffTimeoutHash, Recover: types.FastHotStuffRecover}

// UseHashes sets the hashes of the certifier, which is for the engine which is not Jolteon or chained HotStuff. Call it right after New
// (a certifier is not changed once it is in use). The ECDSA form of the certificates (VerifyQC and VerifyTC without keys) is that of
// Jolteon: an engine with other hashes checks its own certificates with signatures itself, and uses the certifier for the BLS form.
func (c *Certifier) UseHashes(h Hashes) *Certifier {
	c.hashes = h
	return c
}

// New is the certifier of the validators of the genesis. A nil bls is the form with ECDSA signatures; a bls with a key for
// every validator (and for no other) is the BLS form. chainID is needed for the keys.
func New(vals []common.Address, genesis common.Hash, label string, chainID *big.Int, bls map[common.Address]params.BLSKey, self common.Address, own blst.SecretKey) (*Certifier, error) {
	c := &Certifier{vals: vals, index: make(map[common.Address]int, len(vals)), genesis: genesis, quorum: types.JolteonQuorum(len(vals)),
		lists: [][]common.Address{vals}, hashes: JolteonHashes}
	for i, v := range vals {
		c.index[v] = i
	}
	if len(bls) == 0 {
		return c, nil
	}
	if chainID == nil {
		return nil, errors.New("bls-keys need the chain id")
	}
	if len(bls) != len(vals) {
		return nil, fmt.Errorf("bls-keys: %d keys for %d validators", len(bls), len(vals))
	}
	c.domain = blscert.DomainFor(label, chainID, genesis)
	c.keys = make([]blst.PublicKey, len(vals))
	used := make(map[string]common.Address, len(vals))
	for i, v := range vals {
		k, ok := bls[v]
		if !ok {
			return nil, fmt.Errorf("bls-keys: no key for the validator %s", v)
		}
		public, err := blscert.CheckKey(chainID, v, k.Key, k.Proof)
		if err != nil {
			return nil, fmt.Errorf("bls-keys, %s: %w", v, err)
		}
		if other, dup := used[string(k.Key)]; dup {
			return nil, fmt.Errorf("bls-keys, %s and %s have one key", v, other)
		}
		used[string(k.Key)] = v
		c.keys[i] = public
	}
	// the node signs only with the key registered for its own address: the votes name it, and a key registered for another
	// validator would make votes which count for nobody
	if k, ok := bls[self]; ok && own != nil && bytes.Equal(own.PublicKey().Marshal(), k.Key) {
		c.secret = own
	}
	return c, nil
}

// NewWindow is the certifier of a window of lists of validators (consensus/jvals): the QC or the TC needs a quorum in every list,
// and the bitmaps are over the union, the first list in its order and then the others' own members. keyOf gives the BLS key of a
// validator (nil for none: the form with signatures when no validator has one); the keys are already checked (the config, or the
// vote which put the validator in), so nothing is proved again. A key which is missing in the BLS form is an error.
func NewWindow(lists [][]common.Address, keyOf func(common.Address) []byte, genesis common.Hash, label string, chainID *big.Int, self common.Address, own blst.SecretKey) (*Certifier, error) {
	var vals []common.Address
	index := map[common.Address]int{}
	for _, l := range lists {
		for _, a := range l {
			if _, ok := index[a]; !ok {
				index[a] = len(vals)
				vals = append(vals, a)
			}
		}
	}
	c := &Certifier{vals: vals, index: index, genesis: genesis, quorum: types.JolteonQuorum(len(lists[0])), lists: lists, hashes: JolteonHashes}
	if keyOf == nil {
		return c, nil
	}
	if chainID == nil {
		return nil, errors.New("bls-keys need the chain id")
	}
	c.domain = blscert.DomainFor(label, chainID, genesis)
	c.keys = make([]blst.PublicKey, len(vals))
	for i, v := range vals {
		k := keyOf(v)
		if len(k) == 0 {
			return nil, fmt.Errorf("no BLS key for the validator %s", v)
		}
		public, err := blst.PublicKeyFromBytes(k)
		if err != nil {
			return nil, fmt.Errorf("the BLS key of %s: %w", v, err)
		}
		c.keys[i] = public
	}
	if k := keyOf(self); k != nil && own != nil && bytes.Equal(own.PublicKey().Marshal(), k) {
		c.secret = own
	}
	return c, nil
}

// Lists are the lists of the window.
func (c *Certifier) Lists() [][]common.Address { return c.lists }

// minQuorum is the fewest signers a certificate has: the smallest quorum of the lists.
func (c *Certifier) minQuorum() int {
	min := types.JolteonQuorum(len(c.lists[0]))
	for _, l := range c.lists[1:] {
		if q := types.JolteonQuorum(len(l)); q < min {
			min = q
		}
	}
	return min
}

// Union are the validators of all the lists of the window, in the order of the bitmaps of the BLS form.
func (c *Certifier) Union() []common.Address { return c.vals }

// Holds tells whether the signers hold a quorum in every list of the window.
func (c *Certifier) Holds(signed map[common.Address]bool) bool { return c.holds(signed) }

// holds tells whether the signers hold a quorum in every list of the window.
func (c *Certifier) holds(signed map[common.Address]bool) bool {
	for _, l := range c.lists {
		n := 0
		for _, a := range l {
			if signed[a] {
				n++
			}
		}
		if n < types.JolteonQuorum(len(l)) {
			return false
		}
	}
	return true
}

// BLS tells whether the certificates are of the BLS form.
func (c *Certifier) BLS() bool { return len(c.keys) > 0 }

// CanSign tells whether this node can sign votes and timeouts of the BLS form: its key is the one registered for it.
func (c *Certifier) CanSign() bool { return c.secret != nil }

func (c *Certifier) voteMessage(round uint64, hash common.Hash) []byte {
	return blscert.Message(c.domain, c.hashes.Vote(round, hash).Bytes())
}

func (c *Certifier) timeoutMessage(round, highQCRound uint64) []byte {
	return blscert.Message(c.domain, c.hashes.Timeout(c.genesis, round, highQCRound).Bytes())
}

// SignVote is the BLS signature of a vote. It is nil when this node has no key to sign with.
func (c *Certifier) SignVote(round uint64, hash common.Hash) []byte {
	if c.secret == nil {
		return nil
	}
	return c.secret.Sign(c.voteMessage(round, hash)).Marshal()
}

// SignTimeout is the BLS signature of a timeout. It is nil when this node has no key to sign with.
func (c *Certifier) SignTimeout(round, highQCRound uint64) []byte {
	if c.secret == nil {
		return nil
	}
	return c.secret.Sign(c.timeoutMessage(round, highQCRound)).Marshal()
}

// VoteSigner is the validator which signed the vote. In the form with signatures it is the one the signature recovers to,
// and the message names nobody (claimed is the zero address). In the BLS form it is claimed, if it is a validator whose key
// verifies the signature.
func (c *Certifier) VoteSigner(round uint64, hash common.Hash, sig []byte, claimed common.Address) (common.Address, error) {
	if !c.BLS() {
		if claimed != (common.Address{}) {
			return common.Address{}, ErrSigner
		}
		return c.hashes.Recover(c.hashes.Vote(round, hash), sig)
	}
	i, ok := c.index[claimed]
	if !ok {
		return common.Address{}, ErrSigner
	}
	if err := blscert.Verify(c.keys[i], c.voteMessage(round, hash), sig); err != nil {
		return common.Address{}, ErrSigner
	}
	return claimed, nil
}

// TimeoutSigner is VoteSigner for a timeout.
func (c *Certifier) TimeoutSigner(round, highQCRound uint64, sig []byte, claimed common.Address) (common.Address, error) {
	if !c.BLS() {
		if claimed != (common.Address{}) {
			return common.Address{}, ErrSigner
		}
		return c.hashes.Recover(c.hashes.Timeout(c.genesis, round, highQCRound), sig)
	}
	i, ok := c.index[claimed]
	if !ok {
		return common.Address{}, ErrSigner
	}
	if err := blscert.Verify(c.keys[i], c.timeoutMessage(round, highQCRound), sig); err != nil {
		return common.Address{}, ErrSigner
	}
	return claimed, nil
}

// IsValidator tells whether the address is one of the validators.
func (c *Certifier) IsValidator(a common.Address) bool { _, ok := c.index[a]; return ok }

// VerifyQC checks a QC of a round above 0, in the form of the chain.
func (c *Certifier) VerifyQC(qc *types.JolteonQC) error {
	if !c.BLS() {
		return qc.VerifyJoint(c.vals, c.minQuorum(), c.holds)
	}
	if qc == nil || qc.Round == 0 || len(qc.Sigs) != 0 || qc.Agg == nil || qc.Signers == nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidQC, ErrForm)
	}
	signers, err := blscert.VerifyAggregate(c.keys, c.voteMessage(qc.Round, qc.Hash), qc.Agg, qc.Signers, c.minQuorum())
	if err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidQC, err)
	}
	if !c.holds(c.signed(signers)) {
		return fmt.Errorf("%w: the signers do not hold a quorum of every list of the window", types.ErrInvalidQC)
	}
	return nil
}

// QCSigners are the validators which signed a QC, in address order. It checks the QC (VerifyQC) first.
func (c *Certifier) QCSigners(qc *types.JolteonQC) ([]common.Address, error) {
	if err := c.VerifyQC(qc); err != nil {
		return nil, err
	}
	var out []common.Address
	if c.BLS() {
		idx, err := blscert.Signers(len(c.keys), qc.Signers)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", types.ErrInvalidQC, err)
		}
		for _, i := range idx {
			out = append(out, c.vals[i])
		}
	} else {
		hash := c.hashes.Vote(qc.Round, qc.Hash)
		for _, sig := range qc.Sigs {
			a, err := c.hashes.Recover(hash, sig)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", types.ErrInvalidQC, err)
			}
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][:], out[j][:]) < 0 })
	return out, nil
}

func (c *Certifier) signed(idx []int) map[common.Address]bool {
	out := make(map[common.Address]bool, len(idx))
	for _, i := range idx {
		out[c.vals[i]] = true
	}
	return out
}

// VerifyTC checks a TC in the form of the chain: the same rules as the TC of signatures, with the timeouts as groups. The QC
// which it holds is checked against the same window: for a chain whose validators change, the QC has the window of its block
// and the engine checks it itself (VerifyTCOnly).
func (c *Certifier) VerifyTC(tc *types.JolteonTC) error {
	if err := c.VerifyTCOnly(tc); err != nil {
		return err
	}
	if tc.MaxHighQCRound() == 0 {
		return nil
	}
	return c.VerifyQC(tc.HighQC)
}

// VerifyTCOnly is VerifyTC without the check of the QC which the TC holds.
func (c *Certifier) VerifyTCOnly(tc *types.JolteonTC) error {
	if !c.BLS() {
		return tc.VerifyJoint(c.vals, c.minQuorum(), c.genesis, c.holds)
	}
	if tc == nil || tc.Round == 0 {
		return types.ErrInvalidTC
	}
	if len(tc.Entries) != 0 || len(tc.Groups) == 0 || len(tc.Groups) > len(c.vals) {
		return fmt.Errorf("%w: %v", types.ErrInvalidTC, ErrForm)
	}
	// the cheap checks first, before any pairing: the order of the groups, the signers of each (a bitmap of exactly the size of
	// the set), no validator in two groups, a quorum in all, and the QC of the TC. A TC of many groups which cannot be a quorum
	// costs a bitmap and not a pairing for each group.
	seen := make(map[int]bool, len(c.vals))
	var last uint64
	for i, g := range tc.Groups {
		if g.HighQCRound >= tc.Round || i > 0 && g.HighQCRound <= last {
			return fmt.Errorf("%w: the groups are not in the order of their rounds below %d", types.ErrInvalidTC, tc.Round)
		}
		last = g.HighQCRound
		signers, err := blscert.Signers(len(c.vals), g.Signers)
		if err != nil || len(signers) == 0 {
			return fmt.Errorf("%w: the signers of a group", types.ErrInvalidTC)
		}
		for _, s := range signers {
			if seen[s] {
				return fmt.Errorf("%w: a validator in two groups", types.ErrInvalidTC)
			}
			seen[s] = true
		}
	}
	if len(seen) < c.minQuorum() {
		return fmt.Errorf("%w: %d timeouts for %d validators", types.ErrInvalidTC, len(seen), len(c.vals))
	}
	signed := make(map[common.Address]bool, len(seen))
	for i := range seen {
		signed[c.vals[i]] = true
	}
	if !c.holds(signed) {
		return fmt.Errorf("%w: the timeouts do not hold a quorum of every list of the window", types.ErrInvalidTC)
	}
	max := tc.MaxHighQCRound()
	if tc.HighQC == nil || tc.HighQC.Round != max {
		return fmt.Errorf("%w: the QC of the TC is not the highest of the timeouts (%d)", types.ErrInvalidTC, max)
	}
	if max == 0 && !tc.HighQC.IsGenesis(c.genesis) {
		return fmt.Errorf("%w: round 0 and not the genesis QC", types.ErrInvalidTC)
	}
	for _, g := range tc.Groups {
		if _, err := blscert.VerifyAggregate(c.keys, c.timeoutMessage(tc.Round, g.HighQCRound), g.Agg, g.Signers, 1); err != nil {
			return fmt.Errorf("%w: %v", types.ErrInvalidTC, err)
		}
	}
	return nil
}

// BuildQC is the QC of the votes (the signature of each validator which voted, each already checked): in the order of the
// addresses for signatures, as an aggregate and a bitmap in the BLS form.
func (c *Certifier) BuildQC(round uint64, hash common.Hash, votes map[common.Address][]byte) (*types.JolteonQC, error) {
	qc := &types.JolteonQC{Round: round, Hash: hash}
	if !c.BLS() {
		addrs := make([]common.Address, 0, len(votes))
		for a := range votes {
			addrs = append(addrs, a)
		}
		sort.Slice(addrs, func(i, j int) bool { return string(addrs[i][:]) < string(addrs[j][:]) })
		for _, a := range addrs {
			qc.Sigs = append(qc.Sigs, votes[a])
		}
		return qc, nil
	}
	agg, bitmap, err := blscert.Aggregate(c.vals, votes)
	if err != nil {
		return nil, err
	}
	qc.Agg, qc.Signers = agg, bitmap
	return qc, nil
}

// Timeout is a timeout which was checked: the validator, the round of its highest QC and its signature.
type Timeout struct {
	Signer      common.Address
	HighQCRound uint64
	Sig         []byte
}

// BuildTC is the TC of the timeouts of the round, with the highest of their QCs.
func (c *Certifier) BuildTC(round uint64, timeouts []Timeout, high *types.JolteonQC) (*types.JolteonTC, error) {
	tc := &types.JolteonTC{Round: round, HighQC: high}
	sort.Slice(timeouts, func(i, j int) bool { return string(timeouts[i].Signer[:]) < string(timeouts[j].Signer[:]) })
	if !c.BLS() {
		for _, t := range timeouts {
			tc.Entries = append(tc.Entries, types.JolteonTimeout{HighQCRound: t.HighQCRound, Sig: t.Sig})
		}
		return tc, nil
	}
	groups := map[uint64]map[common.Address][]byte{}
	for _, t := range timeouts {
		if groups[t.HighQCRound] == nil {
			groups[t.HighQCRound] = map[common.Address][]byte{}
		}
		groups[t.HighQCRound][t.Signer] = t.Sig
	}
	rounds := make([]uint64, 0, len(groups))
	for r := range groups {
		rounds = append(rounds, r)
	}
	sort.Slice(rounds, func(i, j int) bool { return rounds[i] < rounds[j] })
	for _, r := range rounds {
		agg, bitmap, err := blscert.Aggregate(c.vals, groups[r])
		if err != nil {
			return nil, err
		}
		tc.Groups = append(tc.Groups, types.JolteonTimeoutGroup{HighQCRound: r, Agg: agg, Signers: bitmap})
	}
	return tc, nil
}
