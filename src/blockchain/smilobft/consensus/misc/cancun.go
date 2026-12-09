package misc

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// VerifyCancunHeader checks the fields which the Cancun fork gives the header (EIP-4844 and EIP-4788): before the
// fork the header has none of them, from the fork on it has all of them, and the blob gas follows the parent.
func VerifyCancunHeader(config *params.ChainConfig, parent, header *types.Header) error {
	// the field of the Prague fork, which comes after the ones of the Cancun fork in the header
	if err := VerifyPragueHeader(config, header); err != nil {
		return err
	}
	if !config.IsCancun(header.Number, header.Time) {
		switch {
		case header.ExcessBlobGas != nil:
			return fmt.Errorf("invalid excessBlobGas: have %d, expected nil", *header.ExcessBlobGas)
		case header.BlobGasUsed != nil:
			return fmt.Errorf("invalid blobGasUsed: have %d, expected nil", *header.BlobGasUsed)
		case header.ParentBeaconRoot != nil:
			return fmt.Errorf("invalid parentBeaconRoot, have %#x, expected nil", *header.ParentBeaconRoot)
		}
		return nil
	}
	if header.ParentBeaconRoot == nil {
		return errors.New("header is missing beaconRoot")
	}
	return eip4844.VerifyEIP4844Header(config, parent, header)
}

// VerifyBFTCancunHeader is VerifyCancunHeader for the engines of go-smilo (Tendermint, Sport, SportDAO and
// Istanbul). They have no beacon chain which gives the beacon root of the parent: the root of every block is the
// zero hash, as the one of the genesis block is by EIP-4788.
func VerifyBFTCancunHeader(config *params.ChainConfig, parent, header *types.Header) error {
	if err := VerifyCancunHeader(config, parent, header); err != nil {
		return err
	}
	if header.ParentBeaconRoot != nil && *header.ParentBeaconRoot != (common.Hash{}) {
		return fmt.Errorf("invalid parentBeaconRoot: have %#x, a chain without a beacon chain has the zero hash", *header.ParentBeaconRoot)
	}
	return nil
}

// VerifyNoCancun is the check of the engines which do not support the Cancun fork at all (ethash and clique): the
// fork must not be scheduled for the header and the header has none of its fields.
func VerifyNoCancun(config *params.ChainConfig, header *types.Header, engine string) error {
	if err := VerifyNoPrague(config, header, engine); err != nil {
		return err
	}
	if config.IsCancun(header.Number, header.Time) {
		return fmt.Errorf("%s does not support the cancun fork", engine)
	}
	return VerifyCancunHeader(config, nil, header)
}
