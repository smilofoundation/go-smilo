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
	"github.com/ethereum/go-ethereum/common"
)

// API is the RPC API of the engine (namespace raft).
type API struct{ b *Backend }

// Cluster is what raft_cluster answers.
type Cluster struct {
	Warning string           `json:"warning"`
	Members []common.Address `json:"members"`
	ID      uint64           `json:"id"`
	Leader  uint64           `json:"leader"`
	Term    uint64           `json:"term"`
	Role    string           `json:"role"`
	Running bool             `json:"running"`
	Error   string           `json:"error,omitempty"`
}

// Role is "leader", "follower", "observer" (a node which is not a member), "stopped" when the engine does not run and "failed" when the
// node of the cluster could not start or stopped by itself (raft_cluster has the error).
func (api *API) Role() string { return api.b.role() }

// Leader is the address of the member which leads the cluster, the zero address when there is none.
func (api *API) Leader() common.Address {
	api.b.mu.RLock()
	nd := api.b.nd
	api.b.mu.RUnlock()
	if nd == nil {
		return common.Address{}
	}
	a, _ := api.b.member(nd.leader())
	return a
}

// Cluster describes the cluster as this node sees it, with the warning about what Raft is not.
func (api *API) Cluster() Cluster {
	b := api.b
	c := Cluster{Warning: Warning, Members: b.config.Members, ID: b.id, Role: b.role()}
	b.mu.RLock()
	nd := b.nd
	b.mu.RUnlock()
	if nd != nil {
		c.Running, c.Leader, c.Term = true, nd.leader(), nd.term.Load()
		if err := nd.err(); err != nil {
			c.Running, c.Error = false, err.Error()
		}
	}
	b.mu.RLock()
	if b.startErr != nil {
		c.Error = b.startErr.Error()
	}
	b.mu.RUnlock()
	return c
}

func (b *Backend) role() string {
	b.mu.RLock()
	nd, started, startErr := b.nd, b.started, b.startErr
	b.mu.RUnlock()
	switch {
	case b.id == 0:
		return "observer"
	case startErr != nil || (nd != nil && nd.err() != nil):
		return "failed"
	case !started || nd == nil:
		return "stopped"
	case nd.isLeader():
		return "leader"
	default:
		return "follower"
	}
}
