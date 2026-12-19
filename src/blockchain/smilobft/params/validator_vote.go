package params

import (
	"bytes"
	"maps"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// ValidatorVoting is the setting of the validator votes of a QBFT or HotStuff chain: the first block which may carry one
// (nil: never) and the epoch (0: the default). ok is false for the other engines.
func (c *ChainConfig) ValidatorVoting() (block *big.Int, epoch uint64, ok bool) {
	switch {
	case c.QBFT != nil:
		return c.QBFT.ValidatorVoteBlock, c.QBFT.Epoch, true
	case c.HotStuff != nil:
		return c.HotStuff.ValidatorVoteBlock, c.HotStuff.Epoch, true
	}
	return nil, 0, false
}

// checkValidatorVoteCompatible refuses to move the block of the validator votes, or to change their epoch, once the chain
// has passed that block.
func (c *ChainConfig) checkValidatorVoteCompatible(newcfg *ChainConfig, head *big.Int) *ConfigCompatError {
	stored, storedEpoch, _ := c.ValidatorVoting()
	new, newEpoch, _ := newcfg.ValidatorVoting()
	if isForkIncompatible(stored, new, head) {
		return newBlockCompatError("validator vote block", stored, new)
	}
	if isForked(stored, head) && epochOrDefault(storedEpoch) != epochOrDefault(newEpoch) {
		return newBlockCompatError("validator vote epoch", stored, new)
	}
	return nil
}

func epochOrDefault(epoch uint64) uint64 {
	if epoch == 0 {
		return 30000 // consensus/valvote.DefaultEpoch
	}
	return epoch
}

// BLSKey is the BLS public key of a HotStuff validator and the proof that the validator holds it
// (consensus/hotstuff/blscert): "geth hotstuffblskey" prints them.
type BLSKey struct {
	Key   hexutil.Bytes `json:"key"`
	Proof hexutil.Bytes `json:"proof"`
}

// checkBLSCompatible refuses to move the block of the BLS certificates, or to change the keys it starts from, once the
// chain has passed it.
func (c *ChainConfig) checkBLSCompatible(newcfg *ChainConfig, head *big.Int) *ConfigCompatError {
	stored, storedKeys := c.blsCertificates()
	new, newKeys := newcfg.blsCertificates()
	if isForkIncompatible(stored, new, head) {
		return newBlockCompatError("BLS certificate block", stored, new)
	}
	if isForked(stored, head) {
		if epochOrDefault(c.hotStuffEpoch()) != epochOrDefault(newcfg.hotStuffEpoch()) {
			return newBlockCompatError("BLS certificate epoch", stored, new)
		}
		if !maps.EqualFunc(storedKeys, newKeys, func(a, b BLSKey) bool {
			return bytes.Equal(a.Key, b.Key) && bytes.Equal(a.Proof, b.Proof)
		}) {
			return newBlockCompatError("BLS keys of the certificate block", stored, new)
		}
	}
	return nil
}

func (c *ChainConfig) blsCertificates() (*big.Int, map[common.Address]BLSKey) {
	if c.HotStuff == nil {
		return nil, nil
	}
	return c.HotStuff.BLSBlock, c.HotStuff.BLSKeys
}

func (c *ChainConfig) hotStuffEpoch() uint64 {
	if c.HotStuff == nil {
		return 0
	}
	return c.HotStuff.Epoch
}
