package misc

import (
	"errors"
	"fmt"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// VerifyPragueHeader checks the field which the Prague fork gives the header (EIP-7685): before the fork the
// header has no requests hash, from the fork on it has one. What the hash must be is checked when the block is
// processed: it commits to the requests which the execution of the block gives (types.CalcRequestsHash).
//
// The engines of go-smilo (Tendermint, Sport, SportDAO and Istanbul) have no beacon chain which takes the
// requests of a block (deposits, withdrawals and consolidations), so on a chain without deposit contract and
// without queued requests in the queue contracts the hash is types.EmptyRequestsHash.
func VerifyPragueHeader(config *params.ChainConfig, header *types.Header) error {
	if !config.IsPrague(header.Number, header.Time) {
		if header.RequestsHash != nil {
			return fmt.Errorf("invalid requestsHash, have %#x, expected nil", *header.RequestsHash)
		}
		return nil
	}
	if header.RequestsHash == nil {
		return errors.New("header is missing requestsHash")
	}
	return nil
}

// VerifyNoPrague is the check of the engines which do not support the Prague fork at all (ethash and clique):
// the fork must not be scheduled for the header and the header has none of its fields.
func VerifyNoPrague(config *params.ChainConfig, header *types.Header, engine string) error {
	if config.IsPrague(header.Number, header.Time) {
		return fmt.Errorf("%s does not support the prague fork", engine)
	}
	return VerifyPragueHeader(config, header)
}
