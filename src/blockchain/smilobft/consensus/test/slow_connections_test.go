package test

import (
	"fmt"
	"testing"
)

// The validators keep the chain going when their connections are slow (50KB/s in and out).
func TestTendermintSlowConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	slow := networkRate{50 * 1024, 50 * 1024}
	cases := []*testCase{
		{
			name:          "one slow node",
			numValidators: 5,
			numBlocks:     5,
			networkRates:  map[string]networkRate{"V4": slow},
		},
		{
			name:          "all nodes are slow",
			numValidators: 5,
			numBlocks:     5,
			networkRates: map[string]networkRate{
				"V0": slow, "V1": slow, "V2": slow, "V3": slow, "V4": slow,
			},
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}
