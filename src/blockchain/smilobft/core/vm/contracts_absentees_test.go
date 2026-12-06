package vm

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// absenteesFixture is a committee of four validators of 100 voting power each, written in the state of the omission
// accountability contract as the contract keeps it, with the precompile which derives the absentees of a block from the
// activity proof of its header (Autonity 1.1.1).
type absenteesFixture struct {
	committee     *types.Committee
	keys          []blst.SecretKey
	statedb       *state.StateDB
	committeeSlot []byte
}

func newAbsenteesFixture(t *testing.T) *absenteesFixture {
	var members []types.CommitteeMember
	var keys []blst.SecretKey
	for i := 0; i < 4; i++ {
		key, err := blst.RandKey()
		require.NoError(t, err)
		keys = append(keys, key)
		members = append(members, types.CommitteeMember{
			Address:           common.Address{byte(i + 1)},
			VotingPower:       big.NewInt(100),
			ConsensusKeyBytes: key.PublicKey().Marshal(),
		})
	}
	committee := &types.Committee{Members: members}
	require.NoError(t, committee.Enrich())

	statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	require.NoError(t, err)
	slot := common.LeftPadBytes(big.NewInt(7).Bytes(), DataLen)
	writeCommittee(committee, statedb, params.OmissionAccountabilityContractAddress, slot)
	return &absenteesFixture{committee: committee, keys: keys, statedb: statedb, committeeSlot: slot}
}

// proof is the activity proof of the members at the indexes: the aggregate of their precommits for a block.
func (f *absenteesFixture) proof(t *testing.T, targetHash common.Hash, round int64, targetHeight uint64, signers ...int) *types.AggregateSignature {
	seal := message.PrepareCommittedSeal(targetHash, round, new(big.Int).SetUint64(targetHeight))
	var signatures []blst.Signature
	aggregateSigners := types.NewSigners(f.committee.Len())
	for _, index := range signers {
		signatures = append(signatures, f.keys[index].Sign(seal[:]))
		aggregateSigners.AddSigner(&f.committee.Members[index])
	}
	return &types.AggregateSignature{Signature: blst.AggregateSignatures(signatures).(*blst.BlsSignature), Signers: aggregateSigners}
}

func (f *absenteesFixture) input(mustBeEmpty bool, delta uint64) []byte {
	input := make([]byte, 0, 1+2*DataLen)
	if mustBeEmpty {
		input = append(input, 1)
	} else {
		input = append(input, 0)
	}
	input = append(input, common.LeftPadBytes(new(big.Int).SetUint64(delta).Bytes(), DataLen)...)
	return append(input, f.committeeSlot...)
}

func (f *absenteesFixture) run(input []byte, blockNumber uint64, proof *types.AggregateSignature, round uint64, targetHash common.Hash, caller common.Address) ([]byte, error) {
	context := BlockContext{
		GetHash:            func(uint64) common.Hash { return targetHash },
		ActivityProof:      proof,
		ActivityProofRound: round,
	}
	evm := NewEVM(context, TxContext{}, f.statedb, f.statedb, params.TestChainConfig, Config{})
	ret, _, err := RunPrecompiledContract(&absenteesComputer{}, input, 1_000_000, blockNumber, evm, caller)
	return ret, err
}

// decode reads what the precompile returns: a flag for a faulty proposer, the effort of the proposer (the voting power
// of the proof above the quorum), and the absentees of the block.
func decodeAbsentees(t *testing.T, ret []byte) (faulty bool, effort *big.Int, absentees []common.Address) {
	require.True(t, len(ret) >= 4*DataLen, "returned %d bytes", len(ret))
	faulty = new(big.Int).SetBytes(ret[:DataLen]).Sign() != 0
	effort = new(big.Int).SetBytes(ret[DataLen : 2*DataLen])
	count := int(new(big.Int).SetBytes(ret[3*DataLen : 4*DataLen]).Uint64())
	require.Equal(t, 4*DataLen+count*DataLen, len(ret))
	for i := 0; i < count; i++ {
		absentees = append(absentees, common.BytesToAddress(ret[(4+i)*DataLen:(5+i)*DataLen]))
	}
	return faulty, effort, absentees
}

func TestAbsenteesComputer(t *testing.T) {
	omission := params.OmissionAccountabilityContractAddress
	targetHash := common.HexToHash("0xcafe")
	const delta, round, blockNumber = uint64(5), 2, uint64(20)

	t.Run("only the omission accountability contract may call", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		for _, caller := range []common.Address{{}, params.AutonityContractAddress, common.HexToAddress("0xdeadbeef")} {
			_, err := f.run(f.input(false, delta), blockNumber, nil, round, targetHash, caller)
			require.True(t, errors.Is(err, errUnauthorized), "%s: %v", caller.String(), err)
		}
	})

	t.Run("a malformed input is refused", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		_, err := f.run(f.input(false, delta)[1:], blockNumber, nil, round, targetHash, omission)
		require.True(t, errors.Is(err, errBadInput), "%s: %v", "short input", err)
		bad := f.input(false, delta)
		bad[0] = 2
		_, err = f.run(bad, blockNumber, nil, round, targetHash, omission)
		require.True(t, errors.Is(err, errBadInput), "%s: %v", "the flag is a boolean", err)
	})

	t.Run("the first blocks of an epoch must have no proof", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		ret, err := f.run(f.input(true, delta), blockNumber, nil, round, targetHash, omission)
		require.NoError(t, err)
		faulty, effort, absentees := decodeAbsentees(t, ret)
		require.False(t, faulty)
		require.Zero(t, effort.Sign())
		require.Empty(t, absentees)

		proof := f.proof(t, targetHash, round, blockNumber-delta, 0, 1, 2)
		_, err = f.run(f.input(true, delta), blockNumber, proof, round, targetHash, omission)
		require.True(t, errors.Is(err, errNonEmptyProof), "%s: %v", "a proof where there must be none", err)
	})

	t.Run("a missing proof is the fault of the proposer", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		ret, err := f.run(f.input(false, delta), blockNumber, nil, round, targetHash, omission)
		require.NoError(t, err)
		faulty, _, absentees := decodeAbsentees(t, ret)
		require.True(t, faulty)
		require.Empty(t, absentees)
	})

	t.Run("a proof of a quorum gives the absentees and the effort of the proposer", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		// 3 of the 4 members sign: 300 voting power, a quorum of the 400 is 267 (rounded up)
		proof := f.proof(t, targetHash, round, blockNumber-delta, 0, 1, 3)
		ret, err := f.run(f.input(false, delta), blockNumber, proof, round, targetHash, omission)
		require.NoError(t, err)
		faulty, effort, absentees := decodeAbsentees(t, ret)
		require.False(t, faulty)
		require.Equal(t, []common.Address{f.committee.Members[2].Address}, absentees)
		require.Equal(t, 300-267, int(effort.Int64()), "the power above the quorum")

		// everybody signed: nobody is absent
		proof = f.proof(t, targetHash, round, blockNumber-delta, 0, 1, 2, 3)
		ret, err = f.run(f.input(false, delta), blockNumber, proof, round, targetHash, omission)
		require.NoError(t, err)
		_, effort, absentees = decodeAbsentees(t, ret)
		require.Empty(t, absentees)
		require.Equal(t, 400-267, int(effort.Int64()))
	})

	t.Run("a proof of another block, another round or another height is invalid", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		for name, proof := range map[string]*types.AggregateSignature{
			"another block":  f.proof(t, common.HexToHash("0xbeef"), round, blockNumber-delta, 0, 1, 2),
			"another height": f.proof(t, targetHash, round, blockNumber-delta-1, 0, 1, 2),
			"another round":  f.proof(t, targetHash, round+1, blockNumber-delta, 0, 1, 2),
		} {
			_, err := f.run(f.input(false, delta), blockNumber, proof, round, targetHash, omission)
			require.Error(t, err, name)
		}
	})

	t.Run("a proof below the quorum is invalid", func(t *testing.T) {
		f := newAbsenteesFixture(t)
		proof := f.proof(t, targetHash, round, blockNumber-delta, 0, 1)
		_, err := f.run(f.input(false, delta), blockNumber, proof, round, targetHash, omission)
		require.Error(t, err)
	})
}
