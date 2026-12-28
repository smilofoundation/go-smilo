// Package monadcert makes and checks the certificates of a MonadBFT chain (consensus/monadbft) in the BLS form: the QC of a block, the
// NEC (no-endorsement certificate) and the TC of a view.
//
// Without BLS keys in the genesis a certificate is a list of ECDSA signatures (core/types: MonadChain without Certs) and nothing here is
// used. With them (the key "bls-keys" of the genesis section of the engine) a QC and an NEC are one BLS aggregate and a bitmap over the
// validators of the genesis, and a TC is one aggregate and a bitmap for each pair (view of the tip, view of the QC) which its timeouts
// name. A vote, a timeout and a no-endorsement are then signed with the BLS key, which cannot be recovered to an address: the message
// names its signer, and the signature is checked against the key registered for that validator.
//
// The checks of what a certificate says (the highest tip or QC, the views) are in core/types and are the same for both forms: this
// package checks signatures, and says which pairs the signers signed.
package monadcert

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// Label is the label of the BLS domain of MonadBFT: what a MonadBFT validator signs is not a signature for another engine.
const Label = "monadbft"

var (
	// ErrSigner is returned for a vote, a timeout or a no-endorsement whose signer is not the validator it names, or not a validator.
	ErrSigner = errors.New("a vote, timeout or no-endorsement of a signer which is not the validator it names")
	// ErrForm is returned for a certificate of the other form than the chain has.
	ErrForm = errors.New("a certificate of the other form than the chain has")
)

// Certifier makes and checks certificates for the validators of one chain. It implements types.MonadCerts.
type Certifier struct {
	vals    []common.Address // the index space of the bitmaps: the validators of the genesis, in their order (of a window: the union of its lists)
	index   map[common.Address]int
	genesis common.Hash
	quorum  int
	// lists are the lists of the window: a certificate needs a quorum in each (consensus/jvals). One list, vals, for a chain whose
	// validators do not change.
	lists [][]common.Address

	keys   []blst.PublicKey
	domain common.Hash
	secret blst.SecretKey // the key of this node, nil when it is not the one registered for it

	pairings *atomic.Uint64 // the checks of a signature which cost a pairing, counted: a test of "the cheap checks come first" reads it
}

// Pairings is how many signatures this certifier has checked (each one a pairing): the cost of the messages it was given. The tests use it
// to show that a message which can be refused without a pairing is refused without one.
func (c *Certifier) Pairings() uint64 { return c.pairings.Load() }

// ShareCount makes this certifier count in the counter of the other one: the certifiers of the windows of a node are one count.
func (c *Certifier) ShareCount(o *Certifier) *Certifier {
	c.pairings = o.pairings
	return c
}

func (c *Certifier) verifyOne(key blst.PublicKey, msg, sig []byte) error {
	c.pairings.Add(1)
	return blscert.Verify(key, msg, sig)
}

func (c *Certifier) verifyAggregate(msg, agg, signers []byte, quorum int) error {
	c.pairings.Add(1)
	_, err := blscert.VerifyAggregate(c.keys, msg, agg, signers, quorum)
	return err
}

var _ types.MonadCerts = (*Certifier)(nil)

// New is the certifier of the BLS form of the validators of the genesis: bls has a key (checked, with its proof) for every validator
// and for no other. chainID is needed for the keys. own is the secret key of this node, used only if it is the one registered for self.
func New(vals []common.Address, genesis common.Hash, chainID *big.Int, bls map[common.Address]params.BLSKey, self common.Address, own blst.SecretKey) (*Certifier, error) {
	if len(bls) == 0 {
		return nil, errors.New("monadcert: no bls keys")
	}
	if chainID == nil {
		return nil, errors.New("bls-keys need the chain id")
	}
	if len(bls) != len(vals) {
		return nil, fmt.Errorf("bls-keys: %d keys for %d validators", len(bls), len(vals))
	}
	c := &Certifier{vals: vals, index: make(map[common.Address]int, len(vals)), genesis: genesis, quorum: types.JolteonQuorum(len(vals)),
		domain: blscert.DomainFor(Label, chainID, genesis), keys: make([]blst.PublicKey, len(vals)), lists: [][]common.Address{vals},
		pairings: new(atomic.Uint64)}
	used := make(map[string]common.Address, len(vals))
	for i, v := range vals {
		if _, dup := c.index[v]; dup {
			return nil, fmt.Errorf("bls-keys: the validator %s twice", v)
		}
		c.index[v] = i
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
	// the node signs only with the key registered for its own address: the votes name it, and a key registered for another validator
	// would make votes which count for nobody
	if k, ok := bls[self]; ok && own != nil && bytes.Equal(own.PublicKey().Marshal(), k.Key) {
		c.secret = own
	}
	return c, nil
}

// NewWindow is the certifier of a window of lists of validators (consensus/jvals): a QC, an NEC or the timeouts of a TC need a quorum in
// every list, and the bitmaps are over the union, the first list in its order and then the others' own members (as in consensus/jcert).
// keyOf gives the BLS key of a validator; the keys are already checked (the config, or the vote which put the validator in), so nothing
// is proved again. A key which is missing is an error.
func NewWindow(lists [][]common.Address, keyOf func(common.Address) []byte, genesis common.Hash, chainID *big.Int, self common.Address, own blst.SecretKey) (*Certifier, error) {
	if len(lists) == 0 || len(lists[0]) == 0 {
		return nil, errors.New("monadcert: a window without a list")
	}
	if keyOf == nil {
		return nil, errors.New("monadcert: no bls keys")
	}
	if chainID == nil {
		return nil, errors.New("bls-keys need the chain id")
	}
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
	c := &Certifier{vals: vals, index: index, genesis: genesis, quorum: types.JolteonQuorum(len(lists[0])), lists: lists,
		domain: blscert.DomainFor(Label, chainID, genesis), keys: make([]blst.PublicKey, len(vals)), pairings: new(atomic.Uint64)}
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

// Union are the validators of all the lists of the window, in the order of the bitmaps.
func (c *Certifier) Union() []common.Address { return c.vals }

// holds tells whether the signers (indexes into the union) hold a quorum in every list of the window.
func (c *Certifier) holds(idx []int) bool {
	if len(c.lists) == 1 {
		return len(idx) >= c.quorum
	}
	signed := make(map[common.Address]bool, len(idx))
	for _, i := range idx {
		signed[c.vals[i]] = true
	}
	return types.ListsHolder(c.lists)(signed)
}

// minQuorum is the fewest signers a certificate of the window has: the smallest quorum of its lists.
func (c *Certifier) minQuorum() int {
	min := types.JolteonQuorum(len(c.lists[0]))
	for _, l := range c.lists[1:] {
		if q := types.JolteonQuorum(len(l)); q < min {
			min = q
		}
	}
	return min
}

// verifySigners is the check of an aggregate of one message: the bitmap and the quorum in every list are checked before the pairing.
func (c *Certifier) verifySigners(msg, agg, bitmap []byte) error {
	idx, err := blscert.Signers(len(c.vals), bitmap)
	if err != nil || !c.holds(idx) {
		return blscert.ErrCertificate
	}
	return c.verifyAggregate(msg, agg, bitmap, c.minQuorum())
}

// BLS is true: this is the certifier of the BLS form.
func (c *Certifier) BLS() bool { return true }

// CanSign tells whether this node can sign in the BLS form: its key is the one registered for it.
func (c *Certifier) CanSign() bool { return c.secret != nil }

// IsValidator tells whether the address is one of the validators.
func (c *Certifier) IsValidator(a common.Address) bool { _, ok := c.index[a]; return ok }

func (c *Certifier) voteMessage(view uint64, hash common.Hash) []byte {
	return blscert.Message(c.domain, types.MonadVoteHash(view, hash).Bytes())
}

func (c *Certifier) timeoutMessage(view, tipView, qcView uint64) []byte {
	return blscert.Message(c.domain, types.MonadTimeoutHash(c.genesis, view, tipView, qcView).Bytes())
}

func (c *Certifier) neMessage(view, qcView uint64) []byte {
	return blscert.Message(c.domain, types.MonadNEHash(c.genesis, view, qcView).Bytes())
}

func (c *Certifier) sign(msg []byte) []byte {
	if c.secret == nil {
		return nil
	}
	return c.secret.Sign(msg).Marshal()
}

// SignVote is the BLS signature of a vote (and of a vote for a tip in a timeout: it is a vote of the view of the timeout for the block of
// the tip). It is nil when this node has no key to sign with.
func (c *Certifier) SignVote(view uint64, hash common.Hash) []byte {
	return c.sign(c.voteMessage(view, hash))
}

// SignTimeout is the BLS signature of a timeout. It is nil when this node has no key to sign with.
func (c *Certifier) SignTimeout(view, tipView, qcView uint64) []byte {
	return c.sign(c.timeoutMessage(view, tipView, qcView))
}

// SignNE is the BLS signature of a no-endorsement. It is nil when this node has no key to sign with.
func (c *Certifier) SignNE(view, qcView uint64) []byte { return c.sign(c.neMessage(view, qcView)) }

func (c *Certifier) signer(claimed common.Address, msg, sig []byte) (common.Address, error) {
	i, ok := c.index[claimed]
	if !ok {
		return common.Address{}, ErrSigner
	}
	if err := c.verifyOne(c.keys[i], msg, sig); err != nil {
		return common.Address{}, ErrSigner
	}
	return claimed, nil
}

// VoteSigner is the validator which signed the vote: the one it names, if it is a validator whose key verifies the signature.
func (c *Certifier) VoteSigner(view uint64, hash common.Hash, sig []byte, claimed common.Address) (common.Address, error) {
	return c.signer(claimed, c.voteMessage(view, hash), sig)
}

// TimeoutSigner is VoteSigner for a timeout.
func (c *Certifier) TimeoutSigner(view, tipView, qcView uint64, sig []byte, claimed common.Address) (common.Address, error) {
	return c.signer(claimed, c.timeoutMessage(view, tipView, qcView), sig)
}

// NESigner is VoteSigner for a no-endorsement.
func (c *Certifier) NESigner(view, qcView uint64, sig []byte, claimed common.Address) (common.Address, error) {
	return c.signer(claimed, c.neMessage(view, qcView), sig)
}

// VerifyQC checks the signatures of a QC of a view above 0, in the BLS form.
func (c *Certifier) VerifyQC(qc *types.MonadQC) error {
	if qc == nil || qc.View == 0 || len(qc.Sigs) != 0 || qc.Agg == nil || qc.Signers == nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidMonadQC, ErrForm)
	}
	if err := c.verifySigners(c.voteMessage(qc.View, qc.BlockHash), qc.Agg, qc.Signers); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidMonadQC, err)
	}
	return nil
}

// QCSigners are the validators of the bitmap of a QC which VerifyQC accepted (it does not check the signature again).
func (c *Certifier) QCSigners(qc *types.MonadQC) ([]common.Address, error) {
	idx, err := blscert.Signers(len(c.vals), qc.Signers)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrInvalidMonadQC, err)
	}
	out := make([]common.Address, 0, len(idx))
	for _, i := range idx {
		out = append(out, c.vals[i])
	}
	return out, nil
}

// VerifyNEC checks the signatures of an NEC, in the BLS form.
func (c *Certifier) VerifyNEC(n *types.MonadNEC) error {
	if n == nil || len(n.Sigs) != 0 || n.Agg == nil || n.Signers == nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidMonadNEC, ErrForm)
	}
	if err := c.verifySigners(c.neMessage(n.View, n.HighTipQCView), n.Agg, n.Signers); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidMonadNEC, err)
	}
	return nil
}

// VerifyTimeouts checks the signatures of the timeouts of a TC in the BLS form and says which pairs they signed. The cheap checks come
// before any pairing: the order of the groups, the signers of each (a bitmap of exactly the size of the set), no validator in two groups,
// and a quorum of all. A TC of many groups which cannot be a quorum costs a bitmap and not a pairing for each group.
func (c *Certifier) VerifyTimeouts(tc *types.MonadTC) ([]types.MonadTimeoutKind, error) {
	if tc == nil || tc.View == 0 {
		return nil, types.ErrInvalidMonadTC
	}
	if len(tc.Entries) != 0 || len(tc.Groups) == 0 || len(tc.Groups) > len(c.vals) {
		return nil, fmt.Errorf("%w: %v", types.ErrInvalidMonadTC, ErrForm)
	}
	seen := make(map[int]bool, len(c.vals))
	counts := make([]int, len(tc.Groups))
	for i, g := range tc.Groups {
		if i > 0 {
			p := tc.Groups[i-1]
			if g.TipView < p.TipView || g.TipView == p.TipView && g.QCView <= p.QCView {
				return nil, fmt.Errorf("%w: the groups are not in the order of their views", types.ErrInvalidMonadTC)
			}
		}
		signers, err := blscert.Signers(len(c.vals), g.Signers)
		if err != nil || len(signers) == 0 {
			return nil, fmt.Errorf("%w: the signers of a group", types.ErrInvalidMonadTC)
		}
		for _, s := range signers {
			if seen[s] {
				return nil, fmt.Errorf("%w: a validator in two groups", types.ErrInvalidMonadTC)
			}
			seen[s] = true
		}
		counts[i] = len(signers)
	}
	all := make([]int, 0, len(seen))
	for i := range seen {
		all = append(all, i)
	}
	if !c.holds(all) {
		return nil, fmt.Errorf("%w: %d timeouts for %d validators", types.ErrInvalidMonadTC, len(seen), len(c.vals))
	}
	kinds := make([]types.MonadTimeoutKind, len(tc.Groups))
	for i, g := range tc.Groups {
		if err := c.verifyAggregate(c.timeoutMessage(tc.View, g.TipView, g.QCView), g.Agg, g.Signers, 1); err != nil {
			return nil, fmt.Errorf("%w: %v", types.ErrInvalidMonadTC, err)
		}
		kinds[i] = types.MonadTimeoutKind{TipView: g.TipView, QCView: g.QCView, Count: counts[i]}
	}
	return kinds, nil
}

// BuildQC is the QC of the votes (the signature of each validator which voted, each already checked): an aggregate and a bitmap.
func (c *Certifier) BuildQC(view uint64, hash common.Hash, votes map[common.Address][]byte) (*types.MonadQC, error) {
	agg, bitmap, err := blscert.Aggregate(c.vals, votes)
	if err != nil {
		return nil, err
	}
	return &types.MonadQC{View: view, BlockHash: hash, Agg: agg, Signers: bitmap}, nil
}

// BuildNEC is the NEC of the no-endorsements (each already checked).
func (c *Certifier) BuildNEC(view, qcView uint64, nes map[common.Address][]byte) (*types.MonadNEC, error) {
	agg, bitmap, err := blscert.Aggregate(c.vals, nes)
	if err != nil {
		return nil, err
	}
	return &types.MonadNEC{View: view, HighTipQCView: qcView, Agg: agg, Signers: bitmap}, nil
}

// Timeout is a timeout which was checked: the validator, the views it signed and its signature.
type Timeout struct {
	Signer  common.Address
	TipView uint64
	QCView  uint64
	Sig     []byte
}

// BuildTC is the TC of the timeouts of the view, in groups of the pairs of views, in their order. The caller sets HighTip or HighQC.
func (c *Certifier) BuildTC(view uint64, timeouts []Timeout) (*types.MonadTC, error) {
	type pair struct{ tip, qc uint64 }
	groups := map[pair]map[common.Address][]byte{}
	for _, t := range timeouts {
		k := pair{t.TipView, t.QCView}
		if groups[k] == nil {
			groups[k] = map[common.Address][]byte{}
		}
		groups[k][t.Signer] = t.Sig
	}
	keys := make([]pair, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].tip < keys[j].tip || keys[i].tip == keys[j].tip && keys[i].qc < keys[j].qc
	})
	tc := &types.MonadTC{View: view}
	for _, k := range keys {
		agg, bitmap, err := blscert.Aggregate(c.vals, groups[k])
		if err != nil {
			return nil, err
		}
		tc.Groups = append(tc.Groups, types.MonadTimeoutGroup{TipView: k.tip, QCView: k.qc, Agg: agg, Signers: bitmap})
	}
	return tc, nil
}
