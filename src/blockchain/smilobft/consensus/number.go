package consensus

import "go-smilo/src/blockchain/smilobft/core/types"

// VerifyNumber refuses a header whose number an engine would misread. An engine
// takes a block of number 0 for the genesis, which has no seal to check, and
// looks a parent up with the low 64 bits of a number: the number has to fit in
// 64 bits, and only the genesis of the chain is block 0.
func VerifyNumber(chain ChainHeaderReader, header *types.Header) error {
	if header.Number == nil || !header.Number.IsUint64() {
		return ErrInvalidNumber
	}
	if header.Number.Sign() == 0 {
		if genesis := chain.GetHeaderByNumber(0); genesis == nil || genesis.Hash() != header.Hash() {
			return ErrInvalidNumber
		}
	}
	return nil
}
