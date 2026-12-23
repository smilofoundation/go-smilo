//go:build faulty

package core

import (
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which is faulty in one way (fault_on.go): the three which are not decide the same blocks, and nothing it made
// wrong is committed. Run with:
//
//	go test -tags faulty -run TestFaultyValidator ./src/blockchain/smilobft/consensus/hotstuff/core/
//
// The validator is the leader of view 0 of the first height, so its fault bites at once.
func TestFaultyValidator(t *testing.T) {
	for _, fault := range []string{FaultSilentLeader, FaultWithholdVotes, FaultInvalidProposal, FaultStaleCertificate} {
		fault := fault
		t.Run(fault, func(t *testing.T) {
			sys := newTestSystem(4, 1500) // view 0 must not time out on a loaded machine: three honest votes are a quorum there
			bad := sys.proposerID(0)
			sys.backends[bad].engine.faults.kind = fault
			// what the faulty validator sends, by kind: the fault is on the wire, not only in the code
			var mu sync.Mutex
			sent := map[string]int{}
			note := func(msg *message) {
				mu.Lock()
				defer mu.Unlock()
				switch msg.Code {
				case msgPropose:
					var p proposeMsg
					if rlpDecode(msg.Msg, &p) == nil {
						if blk, ok := p.Proposal.(*types.Block); ok && blk.Root() != (common.Hash{}) {
							sent["proposal-with-bad-root"]++
						} else {
							sent["proposal"]++
						}
					}
				case msgVote:
					sent["vote"]++
				case msgNewView:
					var nv newViewMsg
					if rlpDecode(msg.Msg, &nv) == nil {
						if len(nv.HighQC) > 0 {
							sent["newview-with-qc"]++
						} else {
							sent["newview-without-qc"]++
						}
					}
				}
			}
			// a quorum prepares and locks block A in view 0 and the COMMIT votes are lost: the NEW-VIEW messages carry the QC
			// of A, and the faulty validator says it has none
			sys.setDrop(func(from, to int, msg *message) bool {
				if from == bad {
					note(msg)
				}
				if fault != FaultStaleCertificate {
					return false
				}
				phase, v := phaseOf(msg)
				return phase == phaseCommit && v.Round.Sign() == 0
			})
			sys.start(t)
			var honest []int
			for i := range sys.backends {
				if i != bad {
					honest = append(honest, i)
				}
			}
			blocks := make([]*types.Block, 4)
			for i := range blocks {
				blocks[i] = makeBlockBy(1, uint64(i+1), sys.backends[i].address)
			}
			sys.requestEach(blocks)
			sys.waitCommits(t, honest, 1, 60*time.Second)
			sys.request(2)
			sys.waitCommits(t, honest, 2, 60*time.Second)
			sys.request(3)
			sys.waitCommits(t, honest, 3, 60*time.Second)

			for height := 0; height < 3; height++ {
				want := sys.backends[honest[0]].commits()[height].proposal.Hash()
				for _, i := range honest {
					c := sys.backends[i].commits()[height]
					if c.proposal.Hash() != want {
						t.Fatalf("height %d: validator %d decided %v, validator %d decided %v", height+1, i, c.proposal.Hash(), honest[0], want)
					}
					if root := c.proposal.(*types.Block).Root(); root != (common.Hash{}) {
						t.Fatalf("height %d: validator %d committed a block with the root of the faulty leader: %v", height+1, i, root)
					}
				}
			}
			first := sys.backends[honest[0]].commits()[0]
			mu.Lock()
			defer mu.Unlock()
			t.Logf("the faulty validator sent: %v", sent)
			switch fault {
			case FaultSilentLeader:
				if first.round == 0 {
					t.Fatalf("a block was decided in view 0, the view of the faulty leader")
				}
				if sent["proposal"]+sent["proposal-with-bad-root"] != 0 {
					t.Fatalf("a silent leader sent %d proposals", sent["proposal"]+sent["proposal-with-bad-root"])
				}
			case FaultInvalidProposal:
				if first.round == 0 {
					t.Fatalf("a block was decided in view 0, the view of the faulty leader")
				}
				if sent["proposal-with-bad-root"] == 0 || sent["proposal"] != 0 {
					t.Fatalf("the proposals of the faulty leader: %v", sent)
				}
			case FaultWithholdVotes:
				if sent["vote"] != 0 {
					t.Fatalf("a validator which withholds its votes sent %d", sent["vote"])
				}
				if first.round != 0 {
					t.Fatalf("decided in view %d: three honest votes are a quorum, view 0 does not need the faulty one", first.round)
				}
			case FaultStaleCertificate:
				if sent["newview-without-qc"] == 0 || sent["newview-with-qc"] != 0 {
					t.Fatalf("the NEW-VIEW messages of the faulty validator: %v", sent)
				}
				if first.proposal.Hash() != blocks[bad].Hash() {
					t.Fatalf("decided %v, not block A of the prepared QC (%v): a lock was broken", first.proposal.Hash(), blocks[bad].Hash())
				}
				if first.round == 0 {
					t.Fatal("decided in view 0, where the COMMIT votes are lost")
				}
			}
		})
	}
}
