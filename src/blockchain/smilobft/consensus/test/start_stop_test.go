package test

import (
	"fmt"
	"testing"
	"time"
)

func TestTendermintStopUpToFNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "one node stops at block 1",
			numValidators: 5,
			numBlocks:     10,
			beforeHooks: map[string]hook{
				"V4": hookStopNodeForever("V4", 1),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "one node stops at block 5",
			numValidators: 5,
			numBlocks:     10,
			beforeHooks: map[string]hook{
				"V4": hookStopNodeForever("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "F nodes stop at block 1",
			numValidators: 7,
			numBlocks:     10,
			beforeHooks: map[string]hook{
				"V3": hookStopNodeForever("V3", 1),
				"V4": hookStopNodeForever("V4", 1),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "F nodes stop at block 5",
			numValidators: 7,
			numBlocks:     10,
			beforeHooks: map[string]hook{
				"V3": hookStopNodeForever("V3", 5),
				"V4": hookStopNodeForever("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "F nodes stop at blocks 4,5",
			numValidators: 7,
			numBlocks:     10,
			beforeHooks: map[string]hook{
				"V3": hookStopNodeForever("V3", 4),
				"V4": hookStopNodeForever("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}

func TestTendermintStartStopSingleNode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "one node stops for 5 seconds",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "one node stops for 10 seconds",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "one node stops for 20 seconds",
			numValidators: 5,
			numBlocks:     30,
			beforeHooks: map[string]hook{
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V4": hookStartNode("V4", 20),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}

func TestTendermintStartStopFNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "f nodes stop for 5 seconds at the same block",
			numValidators: 7,
			numBlocks:     15,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f nodes stop for 5 seconds at different blocks",
			numValidators: 7,
			numBlocks:     15,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f nodes stop for 10 seconds at the same block",
			numValidators: 7,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f nodes stop for 10 seconds at different blocks",
			numValidators: 7,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f nodes stop for 10 seconds at the same block",
			numValidators: 7,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f nodes stop for 10 seconds at different blocks",
			numValidators: 7,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}

func TestTendermintStartStopFPlusOneNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "f+1 nodes stop for 5 seconds at the same block",
			numValidators: 5,
			numBlocks:     15,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+1 nodes stop for 5 seconds at different blocks",
			numValidators: 5,
			numBlocks:     15,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+1 nodes stop for 10 seconds at the same block",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+1 nodes stop for 10 seconds at different blocks",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+1 nodes stop for 20 seconds at the same block",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 20),
				"V4": hookStartNode("V4", 20),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+1 nodes stop for 20 seconds at different blocks",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 6),
			},
			afterHooks: map[string]hook{
				"V3": hookStartNode("V3", 20),
				"V4": hookStartNode("V4", 20),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}

func TestTendermintStartStopFPlusTwoNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "f+2 nodes stop for 5 seconds at the same block",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 5),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 5),
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+2 nodes stop for 5 seconds at different blocks",
			numValidators: 5,
			numBlocks:     20,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 4),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 7),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 5),
				"V3": hookStartNode("V3", 5),
				"V4": hookStartNode("V4", 5),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+2 nodes stop for 10 seconds at the same block",
			numValidators: 5,
			numBlocks:     30,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 5),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 10),
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+2 nodes stop for 10 seconds at different blocks",
			numValidators: 5,
			numBlocks:     30,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 4),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 7),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 10),
				"V3": hookStartNode("V3", 10),
				"V4": hookStartNode("V4", 10),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+2 nodes stop for 20 seconds at the same block",
			numValidators: 5,
			numBlocks:     30,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 5),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 20),
				"V3": hookStartNode("V3", 20),
				"V4": hookStartNode("V4", 20),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "f+2 nodes stop for 20 seconds at different blocks",
			numValidators: 5,
			numBlocks:     30,
			beforeHooks: map[string]hook{
				"V2": hookStopNode("V2", 4),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 7),
			},
			afterHooks: map[string]hook{
				"V2": hookStartNode("V2", 20),
				"V3": hookStartNode("V3", 20),
				"V4": hookStartNode("V4", 20),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}

func TestTendermintStartStopAllNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}

	cases := []*testCase{
		{
			name:          "all nodes stop for 60 seconds at different blocks(2+2+1)",
			numValidators: 5,
			numBlocks:     50,
			beforeHooks: map[string]hook{
				"V0": hookStopNode("V0", 3),
				"V1": hookStopNode("V1", 3),
				"V2": hookStopNode("V2", 5),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 7),
			},
			afterHooks: map[string]hook{
				"V0": hookStartNode("V0", 60),
				"V1": hookStartNode("V1", 60),
				"V2": hookStartNode("V2", 60),
				"V3": hookStartNode("V3", 60),
				"V4": hookStartNode("V4", 60),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "all nodes stop for 60 seconds at different blocks (2+3)",
			numValidators: 5,
			numBlocks:     50,
			beforeHooks: map[string]hook{
				"V0": hookStopNode("V0", 3),
				"V1": hookStopNode("V1", 3),
				"V2": hookStopNode("V2", 5),
				"V3": hookStopNode("V3", 5),
				"V4": hookStopNode("V4", 5),
			},
			afterHooks: map[string]hook{
				"V0": hookStartNode("V0", 60),
				"V1": hookStartNode("V1", 60),
				"V2": hookStartNode("V2", 60),
				"V3": hookStartNode("V3", 60),
				"V4": hookStartNode("V4", 60),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "all nodes stop for 30 seconds at the same block",
			numValidators: 5,
			numBlocks:     50,
			beforeHooks: map[string]hook{
				"V0": hookStopNode("V0", 3),
				"V1": hookStopNode("V1", 3),
				"V2": hookStopNode("V2", 3),
				"V3": hookStopNode("V3", 3),
				"V4": hookStopNode("V4", 3),
			},
			afterHooks: map[string]hook{
				"V0": hookStartNode("V0", 30),
				"V1": hookStartNode("V1", 30),
				"V2": hookStartNode("V2", 30),
				"V3": hookStartNode("V3", 30),
				"V4": hookStartNode("V4", 30),
			},
			stopTime: make(map[string]time.Time),
		},
		{
			name:          "all nodes stop for 60 seconds at the same block",
			numValidators: 5,
			numBlocks:     50,
			beforeHooks: map[string]hook{
				"V0": hookStopNode("V0", 3),
				"V1": hookStopNode("V1", 3),
				"V2": hookStopNode("V2", 3),
				"V3": hookStopNode("V3", 3),
				"V4": hookStopNode("V4", 3),
			},
			afterHooks: map[string]hook{
				"V0": hookStartNode("V0", 60),
				"V1": hookStartNode("V1", 60),
				"V2": hookStartNode("V2", 60),
				"V3": hookStartNode("V3", 60),
				"V4": hookStartNode("V4", 60),
			},
			stopTime: make(map[string]time.Time),
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(fmt.Sprintf("test case %s", testCase.name), func(t *testing.T) {
			runTest(t, testCase)
		})
	}
}
