package misc

import (
	"fmt"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// VerifyWithdrawalsHash checks the withdrawals hash of the header of a chain whose engine accepts the
// Shanghai fork but has no withdrawals to give (the BFT engines): it is nil before the fork and the
// root of the empty list from it on. Without this check a header could carry the field on a chain
// which never scheduled the fork, which the headers of earlier releases cannot.
func VerifyWithdrawalsHash(config *params.ChainConfig, header *types.Header) error {
	if !config.IsShanghai(header.Number, header.Time) {
		if header.WithdrawalsHash != nil {
			return fmt.Errorf("invalid withdrawalsHash: have %x, expected nil", header.WithdrawalsHash)
		}
		return nil
	}
	if header.WithdrawalsHash == nil {
		return fmt.Errorf("missing withdrawalsHash")
	}
	if *header.WithdrawalsHash != types.EmptyRootHash {
		return fmt.Errorf("invalid withdrawalsHash: have %x, expected the root of an empty list %x", *header.WithdrawalsHash, types.EmptyRootHash)
	}
	return nil
}

// VerifyNoWithdrawals is the check of the engines which do not support the Shanghai fork at all
// (ethash and clique): the fork must not be scheduled for the header and the hash must be nil.
func VerifyNoWithdrawals(config *params.ChainConfig, header *types.Header, engine string) error {
	if config.IsShanghai(header.Number, header.Time) {
		return fmt.Errorf("%s does not support the shanghai fork", engine)
	}
	if header.WithdrawalsHash != nil {
		return fmt.Errorf("invalid withdrawalsHash: have %x, expected nil", header.WithdrawalsHash)
	}
	return nil
}
