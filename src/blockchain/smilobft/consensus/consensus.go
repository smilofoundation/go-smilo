// Copyright 2019 The go-smilo Authors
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
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/rpc"

	"go-smilo/src/blockchain/smilobft/p2p"

	"go-smilo/src/blockchain/smilobft/core/types"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// ChainHeaderReader defines a small collection of methods needed to access the local
// blockchain during header verification.
type ChainHeaderReader interface {
	// Config retrieves the blockchain's chain configuration.
	Config() *params.ChainConfig

	// CurrentHeader retrieves the current header from the local chain.
	CurrentHeader() *types.Header

	// GetHeader retrieves a block header from the database by hash and number.
	GetHeader(hash common.Hash, number uint64) *types.Header

	// GetHeaderByNumber retrieves a block header from the database by number.
	GetHeaderByNumber(number uint64) *types.Header

	// GetHeaderByHash retrieves a block header from the database by its hash.
	GetHeaderByHash(hash common.Hash) *types.Header

	// EpochByHeight retrieves the epoch (committee, epoch boundaries, eip1559 parameters) of a block height
	// (Autonity 1.1.1: the headers have the epoch only at the epoch blocks).
	EpochByHeight(height uint64) (*types.EpochInfo, error)

	// GetTd retrieves the total difficulty from the database by hash and number.
	GetTd(hash common.Hash, number uint64) *big.Int
}

// ChainReader defines a small collection of methods needed to access the local
// blockchain during header and/or uncle verification.
type ChainReader interface {
	ChainHeaderReader

	// GetBlock retrieves a block from the database by hash and number.
	GetBlock(hash common.Hash, number uint64) *types.Block

	// State returns the dual state database, public and private and a error
	State() (*state.StateDB, *state.StateDB, error)

	// Engine retrieves the chain's consensus engine.
	Engine() Engine
}

// ToChainReader gives the engines of go-smilo, which need the blocks and the state of
// the chain, what they need from the header only chain of the Engine interface. Every
// chain which calls them is a full chain.
func ToChainReader(chain ChainHeaderReader) ChainReader {
	if chain == nil {
		return nil
	}
	if full, ok := chain.(ChainReader); ok {
		return full
	}
	panic("consensus: the chain gives no access to blocks and state")
}

// Engine is an algorithm agnostic consensus engine.
type Engine interface {
	// Author retrieves the Smilo address of the account that minted the given
	// block, which may be different from the header's coinbase if a consensus
	// engine is based on signatures.
	Author(header *types.Header) (common.Address, error)

	// VerifyHeader checks whether a header conforms to the consensus rules of a
	// given engine. Verifying the seal may be done optionally here, or explicitly
	// via the VerifySeal method.
	VerifyHeader(chain ChainHeaderReader, header *types.Header, seal bool) error

	// VerifyHeaders is similar to VerifyHeader, but verifies a batch of headers
	// concurrently. The method returns a quit channel to abort the operations and
	// a results channel to retrieve the async verifications (the order is that of
	// the input slice).
	VerifyHeaders(chain ChainHeaderReader, headers []*types.Header, seals []bool) (chan<- struct{}, <-chan error)

	// VerifyUncles verifies that the given block's uncles conform to the consensus
	// rules of a given engine.
	VerifyUncles(chain ChainReader, block *types.Block) error

	// Prepare initializes the consensus fields of a block header according to the
	// rules of a particular engine. The changes are executed inline.
	Prepare(chain ChainHeaderReader, header *types.Header) error

	// Finalize runs any post-transaction state modifications (e.g. block rewards)
	// and assembles the final block.
	// Note: The block header and state database might be updated to reflect any
	// consensus rules that happen at finalization (e.g. block rewards).
	Finalize(chain ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
		uncles []*types.Header, receipts []*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, error)

	// Seal generates a new block for the given input block with the local miner's
	// seal place on top.
	Seal(chain ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error)

	// SealHash returns the hash of a block prior to it being sealed.
	SealHash(header *types.Header) common.Hash

	// CalcDifficulty is the difficulty adjustment algorithm. It returns the difficulty
	// that a new block should have.
	CalcDifficulty(chain ChainHeaderReader, time uint64, parent *types.Header) *big.Int

	// APIs returns the RPC APIs this consensus engine provides.
	APIs(chain ChainHeaderReader) []rpc.API

	// Protocol returns the protocol for this consensus
	ProtocolOld() Protocol

	// Close terminates any background threads maintained by the consensus engine.
	Close() error
}

// EpochEngine is implemented by the engines of the chains whose blocks end epochs (Tendermint, Autonity 1.1.1).
type EpochEngine interface {
	// FinalizeEpoch runs the post-transaction state modifications of a block: the finalization of the protocol
	// contracts. It returns the receipt of the finalization, which is the last of the block, the epoch which the
	// block ends (nil when it ends none) and the configuration of the contracts.
	FinalizeEpoch(chain ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
		uncles []*types.Header, receipts []*types.Receipt) (*types.Receipt, *types.Epoch, *types.ContractsConfig, error)

	// FinalizeAndAssemble is Finalize of the engine which also gives the contracts config. The receipt of the
	// finalization is appended to the receipts, which the caller has to keep: they are the receipts of the block.
	FinalizeAndAssemble(chain ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
		uncles []*types.Header, receipts *[]*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, *types.ContractsConfig, error)
}

// SyncSlack is implemented by the engines whose head is ahead of the head of a peer by a few blocks all the time, because
// a block is the head when it is certified, and the validators learn of the certificate at different times. The sync
// of the node does not start for a peer which is ahead by no more than the slack.
type SyncSlack interface {
	SyncSlack() uint64
}

// CertifiedByChild is implemented by the engines whose header holds the certificate of its parent and none of its own (Jolteon,
// chained HotStuff, MonadBFT, Fast-HotStuff): a block is certified by the header of its child, so a node which does not run the
// engine (it is not a validator) has a certificate for the parent of the newest block it has, and for no more. The chain makes
// that parent the head of such a node, and keeps the newest block as a block which is not the head (#302). A validator moves
// its head with the certificates which it sees, and it answers false.
type CertifiedByChild interface {
	CertifiedByChild() bool
}

// Handler should be implemented is the consensus needs to handle and send peer's message
type Handler interface {
	// NewChainHead handles a new head block comes
	NewChainHead() error

	// HandleMsg handles a message from peer
	HandleMsg(address common.Address, data p2p.Msg, errCh chan<- error) (bool, error)

	// SetBroadcaster sets the broadcaster to send message to peers
	SetBroadcaster(Broadcaster)

	// SetEnqueuer sets the enqueuer to inject blocks in import queue
	SetEnqueuer(Enqueuer)
}

// MessageChannel is implemented by the engines which send their consensus messages to their peers over a p2p
// capability of their own (Sport, SportDAO and Istanbul), next to eth. The engine sends and handles the message code
// 0x11 and following (see eth/protocols/eth/engine_channel.go). An engine which has no codes (Tendermint: its
// messages go over the consensus network, ACN) has no capability.
type MessageChannel interface {
	// Protocol returns the name of the capability and the number of message codes it has.
	Protocol() (protocolName string, extraMsgCodes uint64)
}

// PoW is a consensus engine based on proof-of-work.
type PoW interface {
	Engine

	// Hashrate returns the current mining hashrate of a PoW consensus engine.
	Hashrate() float64
}

// BFT consensus implementations
type BFT interface {
	Engine

	// Start starts the engine
	Start(ctx context.Context, chain ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error
	// Stop stops the engine
	Stop() error
}

type Syncer interface {
	SyncPeer(address common.Address)
}
