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

package raft

import (
	"context"
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"go.etcd.io/raft/v3/raftpb"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/p2p"
)

// maxMessageBytes bounds what a message of a peer may hold: a block (8 MiB) in an entry, and the rest of the message.
const maxMessageBytes = 9 << 20

// allowed is the messages a member may send: the ones of the protocol between members. The local ones (a proposal, a
// campaign, a heartbeat of the clock, the reports) and the ones which change the leader by order are not accepted from the wire.
var allowed = map[raftpb.MessageType]bool{
	raftpb.MsgApp: true, raftpb.MsgAppResp: true,
	raftpb.MsgVote: true, raftpb.MsgVoteResp: true,
	raftpb.MsgPreVote: true, raftpb.MsgPreVoteResp: true,
	raftpb.MsgSnap:      true,
	raftpb.MsgHeartbeat: true, raftpb.MsgHeartbeatResp: true,
}

var errDecode = errors.New("fail to decode raft message")

// Protocol implements consensus.MessageChannel: the capability the messages of the engine go over.
func (b *Backend) Protocol() (protocolName string, extraMsgCodes uint64) {
	return "raft", 1
}

// HandleMsg implements consensus.Handler. A message of a peer which is not the member it says it is, or which is not
// for this node, is dropped; so is any message while the engine is stopped (the miner stops it while the node syncs, and an error would
// drop the peer which it syncs from).
func (b *Backend) HandleMsg(addr common.Address, msg p2p.Msg, _ chan<- error) (bool, error) {
	if msg.Code != raftMsg {
		return false, nil
	}
	var data []byte
	if err := msg.Decode(&data); err != nil {
		return true, errDecode
	}
	b.mu.RLock()
	nd := b.nd
	b.mu.RUnlock()
	if nd == nil || len(data) > maxMessageBytes {
		return true, nil
	}
	var m raftpb.Message
	if err := m.Unmarshal(data); err != nil {
		return true, errDecode
	}
	from, ok := b.member(m.From)
	if !ok || from != addr || m.To != nd.cfg.id || !allowed[m.Type] {
		b.logger.Debug("Raft: message dropped", "peer", addr, "from", m.From, "to", m.To, "type", m.Type)
		return true, nil
	}
	if m.Type == raftpb.MsgSnap {
		if m.Snapshot == nil {
			b.logger.Debug("Raft: snapshot message without a snapshot", "peer", addr)
			return true, nil
		}
		if err := nd.checkConfState(m.Snapshot.Metadata.ConfState); err != nil {
			b.logger.Warn("Raft: snapshot refused", "peer", addr, "err", err)
			return true, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := nd.step(ctx, m); err != nil {
		b.logger.Debug("Raft: message not taken", "peer", addr, "type", m.Type, "err", err)
	}
	return true, nil
}

// SetBroadcaster implements consensus.Handler.
func (b *Backend) SetBroadcaster(broadcaster consensus.Broadcaster) {
	b.mu.Lock()
	b.broadcaster = broadcaster
	b.mu.Unlock()
}

// SetEnqueuer implements consensus.Handler: the engine inserts the blocks itself.
func (b *Backend) SetEnqueuer(consensus.Enqueuer) {}

// NewChainHead implements consensus.Handler: nothing to do, the apply loop looks at the head when it needs it.
func (b *Backend) NewChainHead() error { return nil }
