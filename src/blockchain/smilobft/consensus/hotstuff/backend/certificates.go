package backend

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// Option is a setting of the engine which is not in the chain config of the engine.
type Option func(*Backend)

// WithBLS gives the chain id and the BLS key of the node, which a chain with BLS certificates ("bls-block") needs.
func WithBLS(chainID *big.Int, key blst.SecretKey) Option {
	return func(sb *Backend) { sb.chainID, sb.blsKey = chainID, key }
}

// newVoting is the voting of the chain config, with the keys of the BLS certificates when the chain has them.
func (sb *Backend) newVoting(config *params.HotStuffConfig) (*valvote.Voting, error) {
	voting := valvote.New(config.ValidatorVoteBlock, config.Epoch)
	if config.BLSBlock == nil {
		return voting, nil
	}
	if config.BLSBlock.Sign() <= 0 {
		return nil, errors.New("hotstuff: bls-block has to be above the genesis block")
	}
	if sb.chainID == nil {
		return nil, errors.New("hotstuff: a chain with bls-block needs the chain id and the BLS key of the node")
	}
	keys := make(map[common.Address][]byte, len(config.BLSKeys))
	used := make(map[string]common.Address, len(config.BLSKeys))
	for validator, k := range config.BLSKeys {
		if _, err := blscert.CheckKey(sb.chainID, validator, k.Key, k.Proof); err != nil {
			return nil, fmt.Errorf("hotstuff: bls-keys, %s: %w", validator, err)
		}
		if other, dup := used[string(k.Key)]; dup {
			return nil, fmt.Errorf("hotstuff: bls-keys, %s and %s have one key", validator, other)
		}
		used[string(k.Key)] = validator
		keys[validator] = k.Key
	}
	return voting.WithKeys(config.BLSBlock, keys, func(validator common.Address, key, proof []byte) error {
		_, err := blscert.CheckKey(sb.chainID, validator, key, proof)
		return err
	}), nil
}

// committee is the certificates of the block after parent: the keys of its validators, and the chain in what they sign.
// It is nil before the block of the BLS certificates.
func (sb *Backend) committee(chain valvote.HeaderReader, parent *types.Header, parents []*types.Header) (*blscert.Committee, error) {
	validators, keys, err := sb.voting.KeysFor(chain, parent, parents)
	if err != nil || validators == nil {
		return nil, err
	}
	if len(keys) != len(validators) {
		return nil, valvote.ErrKeys
	}
	genesis := rawdb.ReadCanonicalHash(sb.db, 0)
	if genesis == (common.Hash{}) {
		return nil, errors.New("hotstuff: the database has no genesis block")
	}
	committee := &blscert.Committee{Order: validators, Keys: make([]blst.PublicKey, len(keys)), Domain: blscert.Domain(sb.chainID, genesis)}
	for i, k := range keys {
		if committee.Keys[i], err = blst.PublicKeyFromBytes(k); err != nil {
			return nil, err
		}
		if validators[i] == sb.address && sb.blsKey != nil && string(sb.blsKey.PublicKey().Marshal()) == string(k) {
			committee.Secret = sb.blsKey
		}
	}
	return committee, nil
}

// Certificates implements hsCore.Backend.Certificates.
func (sb *Backend) Certificates(number uint64) (*blscert.Committee, error) {
	if !sb.voting.Keyed(number) {
		sb.warnUnkeyed(number)
		return nil, nil
	}
	parent := sb.blockchain.GetHeaderByNumber(number - 1)
	if parent == nil {
		return nil, consensus.ErrUnknownAncestor
	}
	committee, err := sb.committee(sb.blockchain, parent, nil)
	if err == nil && committee != nil && committee.Secret == nil && committee.Key(sb.address) != nil {
		sb.logger.Error("HotStuff: the BLS key of this node is not the one registered for its address: it can not vote", "address", sb.address)
	}
	return committee, err
}

// warnUnkeyed says, while there is still time, that a validator has no key for the BLS certificates: at the block of the
// certificates the chain would stop. It says it at the first height and then every hundredth.
func (sb *Backend) warnUnkeyed(number uint64) {
	if sb.blockchain == nil || number == 0 || (number%100 != 0 && !sb.unkeyedChecked.CompareAndSwap(false, true)) {
		return
	}
	parent := sb.blockchain.GetHeaderByNumber(number - 1)
	if parent == nil {
		return
	}
	validators, err := validatorsOf(parent)
	if err != nil {
		return
	}
	if missing := sb.voting.Unkeyed(validators); len(missing) > 0 {
		sb.logger.Error("HotStuff: validators have no key in \"bls-keys\": the chain stops at \"bls-block\" unless it is added before", "validators", missing)
	}
}

// verifyAggregate checks the committed seals of a header of the BLS form.
func (sb *Backend) verifyAggregate(chain valvote.HeaderReader, header, parent *types.Header, parents []*types.Header) error {
	extra, err := types.ExtractBLSExtra(header)
	if err != nil {
		return err
	}
	if len(extra.Signature) == 0 && len(extra.Signers) == 0 {
		return types.ErrEmptyCommittedSeals
	}
	committee, err := sb.committee(chain, parent, parents)
	if err != nil {
		return err
	}
	if committee == nil {
		return types.ErrInvalidCommittedSeals
	}
	message := committee.Message(header.SealHashWithRound(extra.Round).Bytes())
	if _, err := blscert.VerifyAggregate(committee.Keys, message, extra.Signature, extra.Signers, hsCore.QuorumSize(len(committee.Keys))); err != nil {
		return types.ErrInvalidCommittedSeals
	}
	return nil
}
