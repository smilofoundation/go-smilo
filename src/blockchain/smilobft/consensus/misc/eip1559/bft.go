package eip1559

import (
	"errors"
	"fmt"

	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// VerifyBFTGasHeader checks the gas limit, the gas used and the base fee of a header of a BFT engine against its
// parent. Nothing else bounds them: a proposal is executed before the vote, and a London block without a base fee
// can not be executed at all.
//
// The gas limit is checked first: it is what keeps CalcBaseFee from dividing by zero when the parent is a header
// which was not verified itself (a batch of headers is checked against each other).
func VerifyBFTGasHeader(config *params.ChainConfig, parent, header *types.Header) error {
	if header.GasLimit > params.MaxGasLimit {
		return fmt.Errorf("invalid gasLimit: have %v, max %v", header.GasLimit, params.MaxGasLimit)
	}
	if header.GasUsed > header.GasLimit {
		return fmt.Errorf("invalid gasUsed: have %d, gasLimit %d", header.GasUsed, header.GasLimit)
	}
	london, parentLondon := config.IsLondon(header.Number), config.IsLondon(parent.Number)
	parentGasLimit := parent.GasLimit
	if london && !parentLondon {
		parentGasLimit *= params.ElasticityMultiplier
	}
	lowest, highest, ok := misc.GasLimitRange(config.MinGasLimit(), parentGasLimit)
	if !ok || header.GasLimit < lowest || header.GasLimit > highest {
		return fmt.Errorf("invalid gas limit: have %d, want %d to %d (parent %d)", header.GasLimit, lowest, highest, parentGasLimit)
	}
	if !london {
		if header.BaseFee != nil {
			return fmt.Errorf("invalid baseFee before fork: have %d, want <nil>", header.BaseFee)
		}
		return nil
	}
	if header.BaseFee == nil {
		return errors.New("header is missing baseFee")
	}
	if parentLondon && parent.BaseFee == nil {
		return errors.New("parent header is missing baseFee")
	}
	if want := CalcBaseFee(config, parent); header.BaseFee.Cmp(want) != 0 {
		return fmt.Errorf("invalid baseFee: have %s, want %s, parentBaseFee %s, parentGasUsed %d",
			header.BaseFee, want, parent.BaseFee, parent.GasUsed)
	}
	return nil
}
