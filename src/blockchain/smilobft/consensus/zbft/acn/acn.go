// Copyright 2020 The go-ethereum Authors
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

package acn

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/acn/protocol"
	"go-smilo/src/blockchain/smilobft/eth"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/forkid"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

type ACN struct {
	networkID  uint64
	peers      *peerSet
	chain      *core.BlockChain
	wg         sync.WaitGroup
	mu         sync.Mutex // guards stopped and the Add of wg: an Add while Stop waits is a misuse of the wait group
	stopped    bool
	forkFilter forkid.Filter // Fork ID filter, constant across the lifetime of the node
	server     *p2p.Server
	log        log.Logger
	address    common.Address
	cancel     context.CancelFunc
}

func New(stack *node.Node, backend *eth.Smilo, netID uint64) {
	nodeKey, _ := stack.Config().AutonityKeys()
	acn := &ACN{
		peers:      newPeerSet(),
		chain:      backend.BlockChain(),
		networkID:  netID,
		forkFilter: forkid.NewFilter(backend.BlockChain()),
		server:     stack.ConsensusServer(),
		log:        log.New(),
		address:    crypto.PubkeyToAddress(nodeKey.PublicKey),
	}

	acn.server.MaxPeers = math.MaxInt
	stack.RegisterConsensusProtocols(acn.Protocols())
	stack.RegisterLifecycle(acn)
	if handler, ok := acn.chain.Engine().(consensus.Handler); ok {
		handler.SetBroadcaster(acn)
	}
	// once p2p protocol handler is initialized, set it for accountability module for the off-chain accountability protocol.
	backend.FD().SetBroadcaster(acn)
}

// errACNStopped is returned to a peer which connects while the consensus network is stopping.
var errACNStopped = errors.New("consensus network stopped")

// startRunner registers a goroutine in the wait group of the ACN. It tells false when the ACN is stopping: the peers
// which connect then are refused, instead of being added to a wait group which Stop is waiting on.
func (acn *ACN) startRunner() bool {
	acn.mu.Lock()
	defer acn.mu.Unlock()
	if acn.stopped {
		return false
	}
	acn.wg.Add(1)
	return true
}

func (acn *ACN) Start() error {
	ctx, cancel := context.WithCancel(context.Background())
	acn.watchCommittee(ctx)
	acn.cancel = cancel
	return nil
}

func (acn *ACN) Protocols() []p2p.Protocol {
	protos := protocol.MakeProtocols(acn, acn.networkID)
	return protos
}

func (acn *ACN) FindPeers(targets []common.Address) map[common.Address]consensus.Peer {
	return acn.peers.find(targets)
}

func (acn *ACN) FindPeer(target common.Address) (consensus.Peer, bool) {
	return acn.peers.peer(target)
}

// runConsensusPeer registers a `consensus` peer into the consensus peerset and
// starts handling inbound messages.
func (acn *ACN) runConsensusPeer(peer *protocol.Peer, handler protocol.HandlerFunc) error {
	if !acn.startRunner() {
		return errACNStopped
	}
	defer acn.wg.Done()

	genesis := acn.chain.Genesis()
	forkID := forkid.NewID(acn.chain.Config(), acn.chain.Genesis(), acn.chain.CurrentHeader().Number.Uint64(), acn.chain.CurrentHeader().Time)
	if err := peer.Handshake(acn.networkID, genesis.Hash(), forkID, acn.forkFilter); err != nil {
		peer.Log().Debug("Consensus handshake failed", "err", err)
		return err
	}

	if peer.Peer.Inbound() { // only for inbound peers
		ep, err := acn.server.ConsensusEndpoint(peer.ID())
		if err != nil {
			peer.Log().Error("Consensus endpoint verification failed", "err", err)
			return p2p.DiscACNPeerNotReachable
		}

		peer.Log().Debug("verifying connectivity towards consensus endpoint", "ep", ep)
		conn, err := net.DialTimeout("tcp", ep, 5*time.Second)
		if err != nil {
			peer.Log().Error("unable to reach peer consensus endpoint, dropping connection", "error", err, "ep", ep)
			return p2p.DiscACNPeerNotReachable
		}
		_ = conn.Close()
	}

	if err := acn.peers.register(peer); err != nil {
		peer.Log().Error("peer registration failed", "err", err)
		return err
	}
	defer acn.peers.unregister(peer)

	// read consensus msgs from wire and process them
	return handler(peer)
}

func (acn *ACN) Stop() error {
	// Disconnect existing sessions.
	// This also closes the gate for any new registrations on the peer set.
	// sessions which are already established but not added to h.peers yet
	// will exit when they try to register.
	acn.mu.Lock()
	acn.stopped = true
	acn.mu.Unlock()
	if acn.cancel != nil {
		acn.cancel()
	}
	acn.peers.close()
	acn.wg.Wait()

	return nil
}

func (acn *ACN) Chain() *core.BlockChain { return acn.chain }

// RunPeer is invoked when a peer joins on the `acn` protocol.
func (acn *ACN) RunPeer(peer *protocol.Peer, hand protocol.HandlerFunc) error {
	return acn.runConsensusPeer(peer, hand)
}

// PeerInfo retrieves all known `acn` information about a peer.
func (acn *ACN) PeerInfo(id enode.ID) interface{} {
	if p, ok := acn.peers.peerByID(id); ok {
		return p.ConsensusPeerInfo()
	}
	return nil
}

func (acn *ACN) CommitteeEnodes() []*enode.Node {
	return acn.server.Committee()
}
