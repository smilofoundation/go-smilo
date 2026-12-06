package test

import (
	"fmt"
	"time"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// stopNode stops the node of a validator: its p2p server, miner and chain. The chain event
// subscription of the test ends with it (runNode then runs the after hook with a nil block,
// which is where hookStartNode starts the node again).
func (validator *testNode) stopNode() error {
	if err := validator.node.Close(); err != nil {
		return fmt.Errorf("cannot stop a node on block %d: %q", validator.lastBlock, err)
	}
	validator.isRunning = false
	return nil
}

// hookStopNode stops the validator at the given block (use it as a before hook).
func hookStopNode(nodeIndex string, blockNum uint64) hook {
	return func(block *types.Block, validator *testNode, tCase *testCase, currentTime time.Time) error {
		if block.Number().Uint64() == blockNum {
			if err := validator.stopNode(); err != nil {
				return err
			}
			tCase.setStopTime(nodeIndex, currentTime)
		}
		return nil
	}
}

// hookStopNodeForever stops the validator at the given block and does not start it again: the
// test does not wait for it and does not check its chain (use it as a before hook).
func hookStopNodeForever(nodeIndex string, blockNum uint64) hook {
	stop := hookStopNode(nodeIndex, blockNum)
	return func(block *types.Block, validator *testNode, tCase *testCase, currentTime time.Time) error {
		if err := stop(block, validator, tCase, currentTime); err != nil {
			return err
		}
		if !validator.isRunning {
			validator.stoppedForEver = true
		}
		return nil
	}
}

// hookStartNode starts the validator again once it has been stopped for the given number of
// seconds (use it as an after hook: it is called on every tick of the stopped node, with a nil block).
func hookStartNode(nodeIndex string, durationAfterStop float64) hook {
	return func(block *types.Block, validator *testNode, tCase *testCase, currentTime time.Time) error {
		stopTime := tCase.getStopTime(nodeIndex)
		if block == nil && currentTime.Sub(stopTime).Seconds() >= durationAfterStop {
			if err := validator.startNode(false); err != nil {
				return err
			}
			return validator.startService()
		}
		return nil
	}
}
