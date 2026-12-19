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
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/p2p/enr"
	"go-smilo/src/blockchain/smilobft/params"
)

const (
	// softResponseLimit is the target maximum size of replies to data retrievals.
	softResponseLimit = 2 * 1024 * 1024

	// maxResponseSize is the most the items of a reply may take: a message is MaxMessageSize at most, with the request id
	// and the headers of the lists. softResponseLimit is a target which the last item passes; a reply which has items
	// already does not take one more which would go above this.
	maxResponseSize = MaxMessageSize - 1024

	// maxHeadersServe is the maximum number of block headers to serve. This number
	// is there to limit the number of disk lookups.
	maxHeadersServe = 1024

	// maxBodiesServe is the maximum number of block bodies to serve. This number
	// is mostly there to limit the number of disk lookups. With 24KB block sizes
	// nowadays, the practical limit will always be softResponseLimit.
	maxBodiesServe = 1024

	// maxReceiptsServe is the maximum number of block receipts to serve. This
	// number is mostly there to limit the number of disk lookups. With block
	// containing 200+ transactions nowadays, the practical limit will always
	// be softResponseLimit.
	maxReceiptsServe = 1024

	// maxPooledTxServe is the maximum number of pooled transaction lookups to
	// perform per request. Lookups for unknown hashes do not contribute to the
	// response size, so this number is there to bound the work done on requests
	// stuffed with junk hashes.
	maxPooledTxServe = 4096
)

// Handler is a callback to invoke from an outside runner after the boilerplate
// exchanges have passed.
type Handler func(peer *Peer) error

// Backend defines the data retrieval methods to serve remote requests and the
// callback methods to invoke on remote deliveries.
type Backend interface {
	// Chain retrieves the blockchain object to serve data.
	Chain() *core.BlockChain

	// TxPool retrieves the transaction pool object to serve data.
	TxPool() TxPool

	// AcceptTxs retrieves whether transaction processing is enabled on the node
	// or if inbound transactions should simply be dropped.
	AcceptTxs() bool

	// RunPeer is invoked when a peer joins on the `eth` protocol. The handler
	// should do any peer maintenance work, handshakes and validations. If all
	// is passed, control should be given back to the `handler` to process the
	// inbound messages going forward.
	RunPeer(peer *Peer, handler Handler) error

	// PeerInfo retrieves all known `eth` information about a peer.
	PeerInfo(id enode.ID) interface{}

	// Handle is a callback to be invoked when a data packet is received from
	// the remote peer. Only packets not consumed by the protocol handler will
	// be forwarded to the backend.
	Handle(peer *Peer, packet Packet) error
}

// TxPool defines the methods needed by the protocol handler to serve transactions.
type TxPool interface {
	// Get retrieves the transaction from the local txpool with the given hash.
	Get(hash common.Hash) *types.Transaction

	// GetRLP retrieves the RLP-encoded transaction from the local txpool with
	// the given hash.
	GetRLP(hash common.Hash) []byte

	// GetMetadata returns the transaction type and transaction size with the
	// given transaction hash.
	GetMetadata(hash common.Hash) *txpool.TxMetadata
}

// MakeProtocols constructs the P2P protocol definitions for `eth`.
func MakeProtocols(backend Backend, network uint64, disc enode.Iterator) []p2p.Protocol {
	// Smilo: the consensus engine says how the protocol is called, and how many
	// message codes it has (the ones of eth, and the ones of the engine).
	engine := backend.Chain().Engine()
	engineProtocol := engine.ProtocolOld()
	protocols := make([]p2p.Protocol, 0, len(ProtocolVersions)+1)
	link := newEngineLink()
	parts := newReceiptParts()
	for _, version := range ProtocolVersions {
		version := version // Closure

		// an engine can leave a version out of its table (PoWProtocol has no eth/69: no total difficulty in its status)
		if !engineProtocol.HasVersion(version) {
			continue
		}
		length, ok := engineProtocol.Lengths[version]
		if !ok {
			panic(fmt.Sprintf("makeProtocol for unknown version: %d, protocol: %+v", version, engineProtocol))
		}
		protocols = append(protocols, p2p.Protocol{
			Name:    engineProtocol.Name,
			Version: version,
			Length:  length,
			Run: func(p *p2p.Peer, rw p2p.MsgReadWriter) error {
				peer := NewPeer(version, p, rw, backend.TxPool())
				peer.engine = engine
				defer peer.Close()
				defer link.attachPeer(peer)()

				return backend.RunPeer(peer, func(peer *Peer) error {
					defer parts.accept(peer)() // after the handshake: the capability is for the peers of the chain
					return Handle(backend, peer)
				})
			},
			NodeInfo: func() interface{} {
				return nodeInfo(backend.Chain(), network)
			},
			PeerInfo: func(id enode.ID) interface{} {
				return backend.PeerInfo(id)
			},
			Attributes:     []enr.Entry{currentENREntry(backend.Chain())},
			DialCandidates: disc,
		})
	}
	// The receipts of a block which do not fit a message go in parts, over a capability of their own (receipt_parts.go).
	var ethVersions []uint
	for _, protocol := range protocols {
		ethVersions = append(ethVersions, protocol.Version)
	}
	protocols = append(protocols, p2p.Protocol{
		Name:    partsProtocolName,
		Version: 1,
		Length:  partsProtocolLength,
		Run: func(p *p2p.Peer, rw p2p.MsgReadWriter) error {
			return parts.run(backend.Chain(), engineProtocol.Name, ethVersions, p, rw)
		},
	})
	// The engines which gossip over p2p have a capability of their own for it (engine_channel.go).
	handler, isHandler := engine.(consensus.Handler)
	if channel, ok := engine.(consensus.MessageChannel); ok && isHandler {
		if name, codes := channel.Protocol(); name != "" && codes > 0 {
			protocols = append(protocols, p2p.Protocol{
				Name:    name,
				Version: 1,
				Length:  codes,
				Run: func(p *p2p.Peer, rw p2p.MsgReadWriter) error {
					return link.run(handler, p, rw)
				},
			})
		}
	}
	return protocols
}

// NodeInfo represents a short summary of the `eth` sub-protocol metadata
// known about the host peer.
type NodeInfo struct {
	Network    uint64              `json:"network"`    // Ethereum network ID (1=Frontier, 2=Morden, Ropsten=3, Rinkeby=4)
	Difficulty *big.Int            `json:"difficulty"` // Total difficulty of the host's blockchain
	Genesis    common.Hash         `json:"genesis"`    // SHA3 hash of the host's genesis block
	Config     *params.ChainConfig `json:"config"`     // Chain configuration for the fork rules
	Head       common.Hash         `json:"head"`       // Hex hash of the host's best owned block
	Consensus  string              `json:"consensus"`  // Consensus mechanism in use
}

// nodeInfo retrieves some `eth` protocol metadata about the running host node.
func nodeInfo(chain *core.BlockChain, network uint64) *NodeInfo {
	head := chain.CurrentBlock()
	// //Quorum
	//
	// changes done to fetch maxCodeSize dynamically based on the
	// maxCodeSizeConfig changes
	// /Quorum
	chainConfig := chain.Config()
	chainConfig.MaxCodeSize = uint64(chainConfig.GetMaxCodeSize(head.Number) / 1024)

	hash := head.Hash()

	return &NodeInfo{
		Network:    network,
		Difficulty: chain.GetTd(hash, head.Number.Uint64()),
		Genesis:    chain.Genesis().Hash(),
		Config:     chainConfig,
		Head:       head.Hash(),
		Consensus:  chain.Engine().ProtocolOld().Consensus,
	}
}

// Handle is invoked whenever an `eth` connection is made that successfully passes
// the protocol handshake. This method will keep processing messages until the
// connection is torn down.
func Handle(backend Backend, peer *Peer) error {
	errCh := make(chan error, 1)
	for {
		if err := handleMessage(backend, peer, errCh); err != nil {
			peer.Log().Debug("Message handling failed in `eth`", "err", err)
			return err
		}
		select {
		case err := <-errCh:
			peer.Log().Error("Message handling failed ", "err", err)
			return err
		default:
			// do nothing
		}
	}
}

type msgHandler func(backend Backend, msg Decoder, peer *Peer) error
type Decoder interface {
	Decode(val interface{}) error
	Time() time.Time
}

var eth68 = map[uint64]msgHandler{
	NewBlockHashesMsg:             handleNewBlockhashes,
	NewBlockMsg:                   handleNewBlock,
	TransactionsMsg:               handleTransactions,
	NewPooledTransactionHashesMsg: handleNewPooledTransactionHashes,
	GetBlockHeadersMsg:            handleGetBlockHeaders,
	BlockHeadersMsg:               handleBlockHeaders,
	GetBlockBodiesMsg:             handleGetBlockBodies,
	BlockBodiesMsg:                handleBlockBodies,
	GetReceiptsMsg:                handleGetReceipts,
	ReceiptsMsg:                   handleReceipts,
	GetPooledTransactionsMsg:      handleGetPooledTransactions,
	PooledTransactionsMsg:         handlePooledTransactions,
}

// eth/69 has no block announcements and broadcasts, it has the block range update (0x11), and receipts without bloom.
var eth69 = map[uint64]msgHandler{
	BlockRangeUpdateMsg:           handleBlockRangeUpdate,
	TransactionsMsg:               handleTransactions,
	NewPooledTransactionHashesMsg: handleNewPooledTransactionHashes,
	GetBlockHeadersMsg:            handleGetBlockHeaders,
	BlockHeadersMsg:               handleBlockHeaders,
	GetBlockBodiesMsg:             handleGetBlockBodies,
	BlockBodiesMsg:                handleBlockBodies,
	GetReceiptsMsg:                handleGetReceipts,
	ReceiptsMsg:                   handleReceipts69,
	GetPooledTransactionsMsg:      handleGetPooledTransactions,
	PooledTransactionsMsg:         handlePooledTransactions,
}

// handleMessage is invoked whenever an inbound message is received from a remote
// peer. The remote connection is torn down upon returning any error.
func handleMessage(backend Backend, peer *Peer, errCh chan<- error) error {
	// Read the next message from the remote peer, and ensure it's fully consumed
	msg, err := peer.rw.ReadMsg()
	if err != nil {
		return err
	}
	defer msg.Discard()
	if msg.Size > MaxMessageSize {
		return fmt.Errorf("%w: %v > %v", errMsgTooLarge, msg.Size, MaxMessageSize)
	}

	// Quorum: the consensus engine handles its own messages first
	// (eth/69 has the block range update on the code 0x11, which the engines used on eth: it is not theirs.)
	if handler, ok := peer.engine.(consensus.Handler); ok && !(peer.version >= ETH69 && msg.Code == BlockRangeUpdateMsg) {
		addr, ok := peer.Address()
		if !ok {
			log.Warn("eth/protocols/eth/handler.go, handleMessage, pubKey == nil")
			return fmt.Errorf("no public key found for the peer %s", peer.Node().ID().GoString())
		}
		if handled, err := handler.HandleMsg(addr, msg, errCh); handled {
			return err
		}
	}
	// /Quorum

	var handlers = eth68
	if peer.version >= ETH69 {
		handlers = eth69
	}

	// Track the amount of time it takes to serve the request and run the handler
	if metrics.Enabled() {
		h := fmt.Sprintf("%s/%s/%d/%#02x", p2p.HandleHistName, ProtocolName, peer.Version(), msg.Code)
		defer func(start time.Time) {
			sampler := func() metrics.Sample {
				return metrics.ResettingSample(
					metrics.NewExpDecaySample(1028, 0.015),
				)
			}
			metrics.GetOrRegisterHistogramLazy(h, nil, sampler).Update(time.Since(start).Microseconds())
		}(time.Now())
	}
	if handler := handlers[msg.Code]; handler != nil {
		return handler(backend, msg, peer)
	}
	return fmt.Errorf("%w: %v", errInvalidMsgCode, msg.Code)
}
