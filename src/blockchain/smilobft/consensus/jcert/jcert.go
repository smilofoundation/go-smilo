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
	vals    []common.Address
	index   map[common.Address]int
	genesis common.Hash
	quorum  int

	// the BLS form: nil keys is the form with signatures
	keys   []blst.PublicKey
	domain common.Hash
	secret blst.SecretKey // the key of this node, nil when it is not the one registered for it
}

// New is the certifier of the validators of the genesis. A nil bls is the form with ECDSA signatures; a bls with a key for
// every validator (and for no other) is the BLS form. chainID is needed for the keys.
func New(vals []common.Address, genesis common.Hash, label string, chainID *big.Int, bls map[common.Address]params.BLSKey, self common.Address, own blst.SecretKey) (*Certifier, error) {
	c := &Certifier{vals: vals, index: make(map[common.Address]int, len(vals)), genesis: genesis, quorum: types.JolteonQuorum(len(vals))}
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

// BLS tells whether the certificates are of the BLS form.
func (c *Certifier) BLS() bool { return len(c.keys) > 0 }

// CanSign tells whether this node can sign votes and timeouts of the BLS form: its key is the one registered for it.
func (c *Certifier) CanSign() bool { return c.secret != nil }

func (c *Certifier) voteMessage(round uint64, hash common.Hash) []byte {
	return blscert.Message(c.domain, types.JolteonVoteHash(round, hash).Bytes())
}

func (c *Certifier) timeoutMessage(round, highQCRound uint64) []byte {
	return blscert.Message(c.domain, types.JolteonTimeoutHash(c.genesis, round, highQCRound).Bytes())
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
		return types.JolteonRecover(types.JolteonVoteHash(round, hash), sig)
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
		return types.JolteonRecover(types.JolteonTimeoutHash(c.genesis, round, highQCRound), sig)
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
		return qc.Verify(c.vals)
	}
	if qc == nil || qc.Round == 0 || len(qc.Sigs) != 0 || qc.Agg == nil || qc.Signers == nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidQC, ErrForm)
	}
	if _, err := blscert.VerifyAggregate(c.keys, c.voteMessage(qc.Round, qc.Hash), qc.Agg, qc.Signers, c.quorum); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidQC, err)
	}
	return nil
}

// VerifyTC checks a TC in the form of the chain: the same rules as the TC of signatures, with the timeouts as groups.
func (c *Certifier) VerifyTC(tc *types.JolteonTC) error {
	if !c.BLS() {
		return tc.Verify(c.vals, c.genesis)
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
	if len(seen) < c.quorum {
		return fmt.Errorf("%w: %d timeouts for %d validators", types.ErrInvalidTC, len(seen), len(c.vals))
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
	if max == 0 {
		return nil
	}
	return c.VerifyQC(tc.HighQC)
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
