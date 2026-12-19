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

// Package consensus implements different Ethereum consensus engines.
package consensus

import (
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/p2p/enode"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Constants to match up protocol versions and messages.
//
// Every table below needs each of eth.ProtocolVersions: the protocol manager
// takes the number of message codes of a version from the engine's table, and
// panics on a version which is not in it.
const (
	eth65 = 65
	eth67 = 67
	eth68 = 68
	eth69 = 69
	//Istanbul64 = 64
	//Istanbul99 = 99
)

var (
	// Every engine speaks the eth protocol under the name "eth" and with the message codes of eth (17 for eth/68):
	// that is what a go-ethereum node asks for, and p2p computes the code offsets of the capabilities after eth
	// (snap) from the length. The messages of the consensus engines which have their own (Sport, SportDAO and
	// Istanbul) go over a capability of their own, see consensus.Handler.Protocol and eth/protocols/eth/engine_channel.go.
	// Consensus is the name of the mechanism, shown by admin_nodeInfo.
	CliqueProtocol = Protocol{
		Name:      "eth",
		Consensus: "clique",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	// Default: Keep up-to-date with eth/protocol.go
	EthProtocol = Protocol{
		Name:      "eth",
		Consensus: "eth",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	NorewardsProtocol = Protocol{
		Name:      "Norewards",
		Consensus: "Norewards",
		Versions:  []uint{0},
		Lengths:   map[uint]uint64{0: 0},
	}

	IstanbulProtocol = Protocol{
		Name:      "eth",
		Consensus: "istanbul",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	QBFTProtocol = Protocol{
		Name:      "eth",
		Consensus: "qbft",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	HotStuffProtocol = Protocol{
		Name:      "eth",
		Consensus: "hotstuff",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	ZBFTProtocol = Protocol{
		Name:      "eth",
		Consensus: "zbft",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	// PoWProtocol has no eth/69: its status has no total difficulty, which the sync of a chain of proof of work needs.
	PoWProtocol = Protocol{
		Name:      "eth",
		Consensus: "pow",
		Versions:  []uint{eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth68: 17, eth67: 17, eth65: 17},
	}

	FastHotStuffProtocol = Protocol{
		Name:      "eth",
		Consensus: "fasthotstuff",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	MonadBFTProtocol = Protocol{
		Name:      "eth",
		Consensus: "monadbft",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	ChainedHotStuffProtocol = Protocol{
		Name:      "eth",
		Consensus: "chainedhotstuff",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	JolteonProtocol = Protocol{
		Name:      "eth",
		Consensus: "jolteon",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	RaftProtocol = Protocol{
		Name:      "eth",
		Consensus: "raft",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	// Tendermint adds no message code to eth (Autonity 0.13.0): the consensus, sync and accountability messages
	// go over the consensus network (ACN) between the members of the committee.
	TendermintProtocol = Protocol{
		Name:      "eth",
		Consensus: "tendermint",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	SportProtocol = Protocol{
		Name:      "eth",
		Consensus: "smilobft",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}

	SportDAOProtocol = Protocol{
		Name:      "eth",
		Consensus: "smilobftdao",
		Versions:  []uint{eth69, eth68, eth67, eth65},
		Lengths:   map[uint]uint64{eth69: 18, eth68: 17, eth67: 17, eth65: 17},
	}
)

// Protocol defines the protocol of the consensus
type Protocol struct {
	// Official short name of the protocol used during capability negotiation.
	Name string
	// Name of the consensus mechanism, as admin_nodeInfo shows it.
	Consensus string
	// Supported versions of the eth protocol (first is primary).
	Versions []uint
	// Number of implemented message corresponding to different protocol versions.
	Lengths map[uint]uint64
}

// HasVersion tells whether the protocol of the engine has the version of eth.
func (p Protocol) HasVersion(version uint) bool {
	for _, v := range p.Versions {
		if v == version {
			return true
		}
	}
	return false
}

// Enqueuer defines the interface to enqueue blocks to fetcher (Autonity 0.13.0 splits it from the Broadcaster)
type Enqueuer interface {
	// Enqueue add a block into fetcher queue
	Enqueue(id string, block *types.Block)
}

// Broadcaster defines the interface to find peers
type Broadcaster interface {
	// FindPeers retrieves connected peers by addresses
	FindPeers([]common.Address) map[common.Address]Peer

	// FindPeer retrieves a connected peer by its address
	FindPeer(common.Address) (Peer, bool)

	// CommitteeEnodes retrieves the enodes of the committee of the consensus network (Autonity 1.1.1).
	CommitteeEnodes() []*enode.Node
}

// Peer defines the interface to communicate with peer
type Peer interface {
	// Send sends the message to this peer
	Send(msgcode uint64, data interface{}) error
	// SendRaw sends an already RLP-encoded message to this peer
	SendRaw(msgcode uint64, data []byte) error
	// Cache is the set of the messages the peer is known to have (Autonity 0.14.0)
	Cache() *fixsizecache.Cache
	String() string
}

// Place consensus message codes in protocol to break dependency circle in between tendermint and fault detectors.
const (
	MsgProposal uint8 = iota
	MsgPrevote
	MsgPrecommit
	// MsgLightProposal is only used by accountability that it converts full proposal to a lite one
	// which contains just meta-data of a proposal for a sustainable on-chain proof mechanism.
	MsgLightProposal
)

// setting for Autonity accountability protocol, they are a part of consensus.
const (
	ReportingSlotPeriod       = 20  // Each AFD reporting slot holds 20 blocks, each validator response for a slot.
	DeltaBlocks               = 10  // Wait until the GST + delta blocks to start accounting.
	AccountabilityHeightRange = 256 // Default msg buffer range for AFD.
)
