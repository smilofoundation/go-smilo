// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package monadbft

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/p2p"
)

// maxMessageBytes bounds a message of a peer: a block of at most 8 MiB, a QC and a TC in it.
const maxMessageBytes = 9 << 20

// Protocol implements consensus.MessageChannel: the capability the messages of the engine go over.
func (b *Backend) Protocol() (protocolName string, extraMsgCodes uint64) { return "monadbft", 1 }

// HandleMsg implements consensus.Handler. While the engine is stopped (the miner stops it while the node syncs) the
// messages are dropped without an error: an error would drop the peer which the node syncs from.
func (b *Backend) HandleMsg(addr common.Address, msg p2p.Msg, _ chan<- error) (bool, error) {
	if msg.Code != monadMsg {
		return false, nil
	}
	var data []byte
	if err := msg.Decode(&data); err != nil {
		return true, errBadMessage
	}
	b.mu.RLock()
	c := b.core
	b.mu.RUnlock()
	if c == nil || len(data) > maxMessageBytes {
		return true, nil
	}
	if err := c.HandleMessage(addr, data); err != nil && err != errStopped && err != errNotMember {
		return true, err
	}
	return true, nil
}

// SetBroadcaster implements consensus.Handler.
func (b *Backend) SetBroadcaster(broadcaster consensus.Broadcaster) {
	b.mu.Lock()
	b.broadcaster = broadcaster
	b.mu.Unlock()
	b.bmu.Lock()
	b.peerFinder = broadcaster
	b.bmu.Unlock()
}

// SetEnqueuer implements consensus.Handler: the engine puts the blocks in the chain itself.
func (b *Backend) SetEnqueuer(consensus.Enqueuer) {}

// NewChainHead implements consensus.Handler: the engine owns the head, and puts it back on the block of the highest QC
// when something else moved it (a block of a peer which was imported by the sync).
func (b *Backend) NewChainHead() error {
	b.mu.RLock()
	c, bc, started := b.core, b.chain, b.started
	b.mu.RUnlock()
	if c == nil && started && b.sets != nil && bc != nil {
		b.tryJoin() // a node which was voted in begins when a list which has it is the head's
		return nil
	}
	if c == nil || bc == nil {
		return nil
	}
	if h := bc.CurrentBlock(); h != nil {
		if blk := bc.GetBlock(h.Hash(), h.Number.Uint64()); blk != nil {
			go c.OnHead(blk)
		}
	}
	return nil
}
