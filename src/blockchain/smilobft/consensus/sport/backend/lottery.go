// The lottery speaker policy. Every block carries a VRF proof of its proposer
// over the randomness of the parent block. The VRF output is the randomness of
// the block, from which the speakers of the next height are drawn.
//
// A proposer can't choose the output: there is only one for its key and the
// parent, whatever the block contains. It can only decline to propose, and then
// the proposer of the next round decides.

package backend

import (
	"encoding/binary"
	"errors"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/consensus/sport/vrf"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var (
	errInvalidLotteryProof    = errors.New("invalid lottery proof")
	errUnexpectedLotteryProof = errors.New("lottery proof on a chain without the lottery policy")
	errNoLotteryOnChain       = errors.New("the genesis block asks for the lottery speaker policy, but this chain was built without it")
)

// checkLotteryChain refuses to take part in a chain which has the lottery policy
// in its genesis block but was built without it. Before the policy existed, such
// a chain ran round robin.
func (sb *backend) checkLotteryChain(head *types.Block) error {
	if sb.config.SpeakerPolicy != sport.Lottery || head.NumberU64() == 0 {
		return nil
	}
	if _, err := lotterySeed(head.Header()); err != nil {
		return errNoLotteryOnChain
	}
	return nil
}

// lotterySeed returns the randomness of a block which has been verified already.
// The genesis block has no proof, its hash is the first seed.
func lotterySeed(header *types.Header) ([]byte, error) {
	if header.Number.Sign() == 0 {
		return header.Hash().Bytes(), nil
	}
	extra, err := types.ExtractSportExtra(header)
	if err != nil {
		return nil, err
	}
	return vrf.ProofToHash(extra.LotteryProof)
}

// lotteryInput is what the proposer of the block with this number proves.
func lotteryInput(parent *types.Header, number uint64) ([]byte, error) {
	seed, err := lotterySeed(parent)
	if err != nil {
		return nil, err
	}
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], number)
	return append(append([]byte("smilo-sport-lottery"), seed...), n[:]...), nil
}

// addLotteryProof puts this node's proof into the header it is going to seal.
func (sb *backend) addLotteryProof(header, parent *types.Header) error {
	if sb.config.SpeakerPolicy != sport.Lottery {
		return nil
	}
	input, err := lotteryInput(parent, header.Number.Uint64())
	if err != nil {
		return err
	}
	_, proof, err := vrf.Prove(sb.privateKey, input)
	if err != nil {
		return err
	}
	extra, err := types.ExtractSportExtra(header)
	if err != nil {
		return err
	}
	extra.LotteryProof = proof
	payload, err := rlp.EncodeToBytes(&extra)
	if err != nil {
		return err
	}
	header.Extra = append(header.Extra[:types.SportExtraVanity], payload...)
	return nil
}

// verifyLottery checks that the proof of a header is the one of the node which
// sealed it.
func (sb *backend) verifyLottery(header, parent *types.Header) error {
	extra, err := types.ExtractSportExtra(header)
	if err != nil {
		return err
	}
	if sb.config.SpeakerPolicy != sport.Lottery {
		if len(extra.LotteryProof) > 0 {
			return errUnexpectedLotteryProof
		}
		return nil
	}
	proposer, err := crypto.SigToPub(crypto.Keccak256(sigHash(header).Bytes()), extra.Seal)
	if err != nil {
		return err
	}
	input, err := lotteryInput(parent, header.Number.Uint64())
	if err != nil {
		return err
	}
	if _, err := vrf.Verify(proposer, input, extra.LotteryProof); err != nil {
		return errInvalidLotteryProof
	}
	return nil
}
