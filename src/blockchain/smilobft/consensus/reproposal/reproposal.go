// Package reproposal checks a block which a validator got from another one, before it is proposed, voted for or
// proposed again.
package reproposal

import (
	"errors"
	"time"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/trie"
)

// MaxProposalSize is the largest block which a validator takes from another one. A message between validators is 10 MiB
// at most, and a block which was prepared is sent again with certificates or a justification: one which only just fits
// the first time would not fit then, and a lock on it could never be answered. The miner builds no block above 8 MiB.
const MaxProposalSize = 9 << 20

var (
	// ErrTooLarge is returned for a block above MaxProposalSize.
	ErrTooLarge = errors.New("the block is too large for a proposal")
	errHeader   = errors.New("the header of the block has no readable consensus data")
	errBody     = errors.New("the body of the block is not the one of its header")
)

// CheckSize refuses a block which is above MaxProposalSize.
func CheckSize(block *types.Block) error {
	if block.Size() > MaxProposalSize {
		return ErrTooLarge
	}
	return nil
}

// CheckBody refuses a block which is too large (CheckSize), or whose body is not the one of its header. The hash of a
// block, which is what the validators sign, is of the header: who sends a block along can give it another body, and the hash and every signature stay. The
// blocks of these engines have no uncles, and a block in a proposal has no blob sidecars.
func CheckBody(block *types.Block) error {
	if err := CheckSize(block); err != nil {
		return err
	}
	header := block.Header()
	if len(block.Uncles()) != 0 || types.DeriveSha(block.Transactions(), trie.NewStackTrie(nil)) != header.TxHash {
		return errBody
	}
	for _, tx := range block.Transactions() {
		if tx.BlobTxSidecar() != nil {
			return errBody
		}
	}
	if withdrawals := block.Withdrawals(); (header.WithdrawalsHash == nil) != (withdrawals == nil) ||
		withdrawals != nil && types.DeriveSha(withdrawals, trie.NewStackTrie(nil)) != *header.WithdrawalsHash {
		return errBody
	}
	return nil
}

// Clean gives the block of a view or round change of QBFT or HotStuff as its proposer made it. The hash, which the
// certificates are of, says nothing about the committed seals and the round in the header, and nothing about the body:
// whoever sends a block along could change them, and a proposal of the changed block would be refused by every
// validator, view after view. So the seals and the round are emptied, and a block with another body is refused.
func Clean(block *types.Block) (*types.Block, error) {
	header := block.Header()
	switch header.MixDigest {
	case types.QBFTDigest, types.HotStuffDigest:
		header = types.QBFTFilteredHeader(header)
	case types.HotStuffBLSDigest:
		header = types.BLSFilteredHeader(header, 0)
	}
	if header == nil {
		return nil, errHeader
	}
	if err := CheckBody(block); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// FutureDelay is how long a proposal whose time is ahead of the clock waits before it is looked at again. The time is
// the proposer's: as an int64 one which no clock reaches is a time in the past, the delay is negative, and the proposal
// would be handled again at once, over and over.
func FutureDelay(blockTime uint64, now time.Time) time.Duration {
	const far = 1 << 40 // about 34 thousand years; Sub saturates
	return time.Unix(int64(min(blockTime, far)), 0).Sub(now)
}
