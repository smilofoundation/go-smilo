package types

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The lookup of committee members is built once and kept in the header. A copy of a header
// which has been looked up must not carry that lookup: the copy can get another committee
// (the sealed block of a proposal, a header prepared from its parent).
func TestCopiedHeaderLooksUpItsOwnCommittee(t *testing.T) {
	a, b := common.HexToAddress("0xa"), common.HexToAddress("0xb")
	header := &Header{Number: big.NewInt(1), Committee: Committee{{Address: a, VotingPower: big.NewInt(1)}}}
	if header.CommitteeMember(a) == nil {
		t.Fatal("member of the committee not found")
	}

	for name, cpy := range map[string]*Header{
		"CopyHeader": CopyHeader(header),
		"WithSeal":   NewBlockWithHeader(&Header{Number: big.NewInt(1)}).WithSeal(header).Header(),
	} {
		cpy.Committee = Committee{{Address: b, VotingPower: big.NewInt(1)}}
		if cpy.CommitteeMember(b) == nil {
			t.Errorf("%s: the member of the new committee is not found", name)
		}
		if cpy.CommitteeMember(a) != nil {
			t.Errorf("%s: a member of the old committee is found", name)
		}
	}
}

// Copying a header while another goroutine looks up a member of its committee is what the
// miner does (seal a block, hash a header which a chain indexer copies): the copy must not
// read the lookup state of the header (run with -race).
func TestCopyHeaderWhileLookingUpMembers(t *testing.T) {
	a := common.HexToAddress("0xa")
	for round := 0; round < 200; round++ {
		header := &Header{Number: big.NewInt(1), Committee: Committee{{Address: a, VotingPower: big.NewInt(1)}}}
		done := make(chan struct{})
		go func() {
			defer close(done)
			header.CommitteeMember(a)
		}()
		cpy := CopyHeader(header)
		<-done
		if cpy.CommitteeMember(a) == nil {
			t.Fatal("member of the committee not found in the copy")
		}
	}
}
