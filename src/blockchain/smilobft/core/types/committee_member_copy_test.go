package types

import (
	"math/big"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// The committee of the test engines has members without a decoded consensus key (only the bytes): the comparison and
// the copy of such a committee must not dereference the key (TestTendermintOneMalicious panicked on it).
func TestCommitteeOfMembersWithoutDecodedKey(t *testing.T) {
	a, b := common.HexToAddress("0xa"), common.HexToAddress("0xb")
	committee := &Committee{Members: []CommitteeMember{
		{Address: a, VotingPower: big.NewInt(1), ConsensusKeyBytes: []byte{1}},
		{Address: b, VotingPower: big.NewInt(2), ConsensusKeyBytes: []byte{2}, Index: 1},
	}}

	cpy := committee.Copy()
	require.True(t, committee.Equal(cpy))
	require.NotEmpty(t, cpy.String())

	cpy.Members[0].ConsensusKeyBytes[0] = 9
	require.False(t, committee.Equal(cpy), "a copy shares no key bytes with its original")
	require.Equal(t, byte(1), committee.Members[0].ConsensusKeyBytes[0])
	cpy.Members[0].VotingPower.SetInt64(5)
	require.Equal(t, int64(1), committee.Members[0].VotingPower.Int64(), "a copy shares no voting power with its original")
}

// The lookup of the members is built once by the first call and kept by the committee: a copy has the committee of
// its own, which is what a header prepared from its parent or a sealed proposal relies on.
func TestCopiedCommitteeLooksUpItsOwnMembers(t *testing.T) {
	a, b := common.HexToAddress("0xa"), common.HexToAddress("0xb")
	committee := &Committee{Members: []CommitteeMember{{Address: a, VotingPower: big.NewInt(1)}}}
	require.NotNil(t, committee.MemberByAddress(a))

	cpy := committee.Copy()
	cpy.Members = []CommitteeMember{{Address: b, VotingPower: big.NewInt(1)}}
	cpy.membersMap = nil // what a copy which changes its members has to do: the lookup is rebuilt on the first call
	require.NotNil(t, cpy.MemberByAddress(b))
	require.Nil(t, cpy.MemberByAddress(a))
}

// Copying a committee while another goroutine looks up a member is what the engine does (the aggregator and the core
// read the committee of an epoch while the chain copies it): run with -race.
func TestCopyCommitteeWhileLookingUpMembers(t *testing.T) {
	a := common.HexToAddress("0xa")
	for round := 0; round < 200; round++ {
		committee := &Committee{Members: []CommitteeMember{{Address: a, VotingPower: big.NewInt(1)}}}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			committee.MemberByAddress(a)
		}()
		cpy := committee.Copy()
		wg.Wait()
		require.NotNil(t, cpy.MemberByAddress(a))
	}
}
