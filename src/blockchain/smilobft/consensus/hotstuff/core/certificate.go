package core

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// From the block of the BLS certificates on, a vote is a BLS signature, a QC is one aggregate signature with a bitmap of
// the signers, and so are the committed seals of the header. Before it, they are ECDSA signatures in a list. c.cert says
// which: nil is the list. The messages keep their ECDSA signature in both, which says who sent them.

var errNotMyKey = errors.New("the BLS key of this node is not the one registered for its address")

// proposeData is what the BLS signature of a leader over its proposal signs, in the data of no vote.
func proposeData(view *istanbul.View, digest common.Hash) []byte { return voteData(0, view, digest) }

// certificates is what the height needs, nil before the block of the BLS certificates.
func (c *core) certificates(number uint64) *blscert.Committee {
	cert, err := c.backend.Certificates(number)
	if err != nil {
		c.logger.Error("No BLS keys for the validators of this height: nothing is signed or accepted", "number", number, "err", err)
		return &blscert.Committee{}
	}
	return cert
}

// sign is the signature of this validator over the data of a vote.
func (c *core) sign(data []byte) ([]byte, error) {
	if c.cert == nil {
		return c.backend.Sign(data)
	}
	if c.cert.Secret == nil {
		return nil, errNotMyKey
	}
	return c.cert.Secret.Sign(c.cert.Message(data)).Marshal(), nil
}

// checkSignature checks the signature of a validator over the data of a vote.
func (c *core) checkSignature(data []byte, validator common.Address, signature []byte) error {
	if c.cert == nil {
		if len(signature) != types.BFTExtraSeal {
			return errInvalidVoteSignature
		}
		return c.backend.CheckSignature(data, validator, signature)
	}
	key := c.cert.Key(validator)
	if key == nil {
		return errInvalidVoteSignature
	}
	return blscert.Verify(key, c.cert.Message(data), signature)
}

// certify makes the QC of the votes.
func (c *core) certify(phase uint64, digest common.Hash, votes map[common.Address][]byte) (*qc, error) {
	q := &qc{Phase: phase, View: c.currentView(), Digest: digest}
	if c.cert == nil {
		q.Sigs = sortedVotes(votes)
		return q, nil
	}
	aggregate, signers, err := blscert.Aggregate(c.cert.Order, votes)
	if err != nil {
		return nil, err
	}
	q.Sigs, q.Signers = [][]byte{aggregate}, signers
	return q, nil
}

// sealsOf is what Commit writes into the header for the COMMIT QC: the seals, or the aggregate and the bitmap.
func (c *core) sealsOf(q *qc) [][]byte {
	if c.cert != nil {
		return [][]byte{common.CopyBytes(q.Sigs[0]), common.CopyBytes(q.Signers)}
	}
	seals := make([][]byte, len(q.Sigs))
	for i, s := range q.Sigs {
		seals[i] = common.CopyBytes(s)
	}
	return seals
}
