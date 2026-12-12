package acn

import (
	"context"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"

	"github.com/ethereum/go-ethereum/log"
)

// enodeSource is the engine which knows the enodes of a committee.
type enodeSource interface {
	EnodesOf(committee *types.Committee) []*enode.Node
}

func (acn *ACN) watchCommittee(ctx context.Context) {
	if !acn.startRunner() {
		return
	}

	chainHeadCh := make(chan core.ChainHeadEvent)
	chainHeadSub := acn.chain.SubscribeChainHeadEvent(chainHeadCh)

	epochHeadCh := make(chan core.EpochHeadEvent)
	epochHeadSub := acn.chain.SubscribeEpochHeadEvent(epochHeadCh)

	// the enodes of the committee come from the engine (the config of the genesis for now): nothing is read from a contract
	updateConsensusEnodes := func(committee *types.Committee) {
		engine, ok := acn.chain.Engine().(enodeSource)
		if !ok {
			acn.log.Error("The consensus engine has no enodes for the committee")
			return
		}
		list := engine.EnodesOf(committee)
		acn.server.UpdateConsensusEnodes(list, list)
	}

	wasValidating := false

	// read the committee from the epoch of the head
	currentHead := acn.chain.CurrentBlock()
	epoch, err := acn.chain.EpochByHeight(currentHead.Number.Uint64())
	if err != nil {
		panic(err)
	}

	committee := epoch.Committee
	if committee.MemberByAddress(acn.address) != nil { //nolint
		updateConsensusEnodes(committee)
		wasValidating = true
	}

	go func() {
		defer acn.wg.Done()
		defer epochHeadSub.Unsubscribe()
		defer chainHeadSub.Unsubscribe()
		for {
			select {
			case ev := <-chainHeadCh:
				acn.server.SetCurrentBlockNumber(ev.Header.Number.Uint64())
			case ev := <-epochHeadCh:
				committee = ev.Header.Epoch.Committee
				// check if the local node belongs to the consensus committee.
				if committee.MemberByAddress(acn.address) == nil {
					// if the local node was part of the committee set for the previous block
					// there is no longer the need to retain the full connections and the
					// consensus engine enabled.
					if wasValidating {
						log.Info("Node is no longer part of the committee, disconnecting from consensus network")
						acn.server.UpdateConsensusEnodes(nil, nil)
						wasValidating = false
					}
					continue
				}
				updateConsensusEnodes(committee)
				wasValidating = true
			// Err() channel will be closed when unsubscribing.
			case <-epochHeadSub.Err():
				return
			case <-chainHeadSub.Err():
				return
			case <-ctx.Done():
				return
			}
		}
	}()
}
