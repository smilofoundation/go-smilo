package test

import (
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/consensus"
	tendermintBackend "go-smilo/src/blockchain/smilobft/consensus/tendermint/backend"
)

// A byzantine proposer (V4) changes the committee of the blocks it proposes: the honest validators
// have to refuse them (the committee of a header is what the contract computes) and go on without
// a block of V4 with another committee. The test fails when the byzantine validator made no such
// block (the engine did not run), or when an honest validator kept one.
func TestTendermintOneMalicious(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	newCase := func(name string, malicious func(*testing.T, consensus.Engine, tendermintBackend.Changes, map[common.Hash]uint64, map[common.Hash]uint64) consensus.Engine) *testCase {
		added := make(map[common.Hash]uint64)
		removed := make(map[common.Hash]uint64)
		changed := tendermintBackend.NewChanges()
		return &testCase{
			name:          name,
			numValidators: 5,
			numBlocks:     10,
			maliciousPeers: map[string]injectors{
				"V4": {
					cons: func(basic consensus.Engine) consensus.Engine {
						return malicious(t, basic, changed, removed, added)
					},
				},
			},
			addedValidatorsBlocks:   added,
			removedValidatorsBlocks: removed,
			changedValidators:       changed,
		}
	}

	cases := []*testCase{
		newCase("replace a valid validator with invalid one", func(t *testing.T, e consensus.Engine, c tendermintBackend.Changes, r, a map[common.Hash]uint64) consensus.Engine {
			return tendermintBackend.NewReplaceValidator(t, e, c, r, a)
		}),
		newCase("add a validator", func(t *testing.T, e consensus.Engine, c tendermintBackend.Changes, r, a map[common.Hash]uint64) consensus.Engine {
			return tendermintBackend.NewAddValidator(t, e, c, r, a)
		}),
		newCase("remove a validator", func(t *testing.T, e consensus.Engine, c tendermintBackend.Changes, r, a map[common.Hash]uint64) consensus.Engine {
			return tendermintBackend.NewRemoveValidator(t, e, c, r, a)
		}),
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}
