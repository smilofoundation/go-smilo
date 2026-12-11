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

package eth

import (
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core/forkid"
	"github.com/ethereum/go-ethereum/metrics"
	"go-smilo/src/blockchain/smilobft/p2p"
)

const (
	// handshakeTimeout is the maximum allowed time for the `eth` handshake to
	// complete before dropping the connection.= as malicious.
	handshakeTimeout = 5 * time.Second
)

// Handshake executes the eth protocol handshake, negotiating version number, network IDs, genesis block and, by
// the version, the difficulty and head (eth/68) or the range of blocks the node has (eth/69, where rangeMsg
// is the one of the head of the chain).
func (p *Peer) Handshake(network uint64, td *big.Int, head common.Hash, genesis common.Hash, forkID forkid.ID, forkFilter forkid.Filter, rangeMsg BlockRangeUpdatePacket) error {
	// Send out own handshake in a new thread
	errc := make(chan error, 2)

	var (
		status   StatusPacket   // eth/68, safe to read after two values have been received from errc
		status69 StatusPacket69 // eth/69, the same
	)
	go func() {
		if p.version >= ETH69 {
			errc <- p2p.Send(p.rw, StatusMsg, &StatusPacket69{
				ProtocolVersion: uint32(p.version),
				NetworkID:       network,
				Genesis:         genesis,
				ForkID:          forkID,
				EarliestBlock:   rangeMsg.EarliestBlock,
				LatestBlock:     rangeMsg.LatestBlock,
				LatestBlockHash: rangeMsg.LatestBlockHash,
			})
			return
		}
		errc <- p2p.Send(p.rw, StatusMsg, &StatusPacket{
			ProtocolVersion: uint32(p.version),
			NetworkID:       network,
			TD:              td,
			Head:            head,
			Genesis:         genesis,
			ForkID:          forkID,
		})
	}()
	go func() {
		if p.version >= ETH69 {
			errc <- p.readStatus69(network, &status69, genesis, forkFilter)
			return
		}
		errc <- p.readStatus(network, &status, genesis, forkFilter)
	}()
	timeout := time.NewTimer(handshakeTimeout)
	defer timeout.Stop()
	for i := 0; i < 2; i++ {
		select {
		case err := <-errc:
			if err != nil {
				markError(p, err)
				return err
			}
		case <-timeout.C:
			markError(p, p2p.DiscReadTimeout)
			return p2p.DiscReadTimeout
		}
	}
	if p.version >= ETH69 {
		p.SetBlockRange(BlockRangeUpdatePacket{
			EarliestBlock:   status69.EarliestBlock,
			LatestBlock:     status69.LatestBlock,
			LatestBlockHash: status69.LatestBlockHash,
		})
		return nil
	}
	p.td, p.head = status.TD, status.Head

	// TD at mainnet block #7753254 is 76 bits. If it becomes 100 million times
	// larger, it will still fit within 100 bits
	if tdlen := p.td.BitLen(); tdlen > 100 {
		return fmt.Errorf("too large total difficulty: bitlen %d", tdlen)
	}
	return nil
}

// readStatus reads the remote handshake message of eth/68.
func (p *Peer) readStatus(network uint64, status *StatusPacket, genesis common.Hash, forkFilter forkid.Filter) error {
	if err := p.readStatusMsg(status); err != nil {
		return err
	}
	return p.checkStatus(network, status.NetworkID, status.ProtocolVersion, status.Genesis, genesis, status.ForkID, forkFilter)
}

// readStatus69 reads the remote handshake message of eth/69.
func (p *Peer) readStatus69(network uint64, status *StatusPacket69, genesis common.Hash, forkFilter forkid.Filter) error {
	if err := p.readStatusMsg(status); err != nil {
		return err
	}
	if err := p.checkStatus(network, status.NetworkID, status.ProtocolVersion, status.Genesis, genesis, status.ForkID, forkFilter); err != nil {
		return err
	}
	rangeMsg := BlockRangeUpdatePacket{EarliestBlock: status.EarliestBlock, LatestBlock: status.LatestBlock, LatestBlockHash: status.LatestBlockHash}
	if err := rangeMsg.Validate(); err != nil {
		return fmt.Errorf("%w: %v", errInvalidBlockRange, err)
	}
	return nil
}

// readStatusMsg reads the first message of the connection into dst.
func (p *Peer) readStatusMsg(dst interface{}) error {
	msg, err := p.rw.ReadMsg()
	if err != nil {
		return err
	}
	if msg.Code != StatusMsg {
		return fmt.Errorf("%w: first msg has code %x (!= %x)", errNoStatusMsg, msg.Code, StatusMsg)
	}
	if msg.Size > MaxMessageSize {
		return fmt.Errorf("%w: %v > %v", errMsgTooLarge, msg.Size, MaxMessageSize)
	}
	// Decode the handshake and make sure everything matches
	if err := msg.Decode(dst); err != nil {
		return fmt.Errorf("%w: message %v: %v", errDecode, msg, err)
	}
	return nil
}

// checkStatus compares the fields every status has with our own.
func (p *Peer) checkStatus(network, peerNetwork uint64, peerVersion uint32, peerGenesis, genesis common.Hash, peerForkID forkid.ID, forkFilter forkid.Filter) error {
	if peerNetwork != network {
		return fmt.Errorf("%w: %d (!= %d)", errNetworkIDMismatch, peerNetwork, network)
	}
	if uint(peerVersion) != p.version {
		return fmt.Errorf("%w: %d (!= %d)", errProtocolVersionMismatch, peerVersion, p.version)
	}
	if peerGenesis != genesis {
		return fmt.Errorf("%w: %x (!= %x)", errGenesisMismatch, peerGenesis, genesis)
	}
	if err := forkFilter(peerForkID); err != nil {
		return fmt.Errorf("%w: %v", errForkIDRejected, err)
	}
	return nil
}

// markError registers the error with the corresponding metric.
func markError(p *Peer, err error) {
	if !metrics.Enabled() {
		return
	}
	m := meters.get(p.Inbound())
	switch {
	case errors.Is(err, errNetworkIDMismatch):
		m.networkIDMismatch.Mark(1)
	case errors.Is(err, errProtocolVersionMismatch):
		m.protocolVersionMismatch.Mark(1)
	case errors.Is(err, errGenesisMismatch):
		m.genesisMismatch.Mark(1)
	case errors.Is(err, errForkIDRejected):
		m.forkidRejected.Mark(1)
	case errors.Is(err, p2p.DiscReadTimeout):
		m.timeoutError.Mark(1)
	default:
		m.peerError.Mark(1)
	}
}
