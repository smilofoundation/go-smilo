package protocol

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

var (
	ProposalWriteBg  = bufferedGauge{} // time to write proposal to wire
	PrevoteWriteBg   = bufferedGauge{} // time to write prevote to wire
	PrecommitWriteBg = bufferedGauge{} // time to write precommit to wire
	DefaultWriteBg   = bufferedGauge{}
)

const (
	buckets = 199
	entries = 10
)

// Peer is a collection of relevant information we have about a `acn` peer.
type Peer struct {
	id      enode.ID // Unique ID for the peer, cached
	address common.Address

	*p2p.Peer                   // The embedded P2P package peer
	rw        p2p.MsgReadWriter // Input/output streams for snap
	version   uint              // Protocol version negotiated
	cache     *fixsizecache.Cache
}

// peerInfo represents a short summary of the `acn` protocol metadata known
// about a connected peer.
type peerInfo struct {
	Version uint `json:"version"` // Acn protocol version negotiated
}

// NewPeer create a wrapper for a network connection and negotiated  protocol
// version.
func NewPeer(version uint, p *p2p.Peer, rw p2p.MsgReadWriter) *Peer {
	peer := &Peer{
		id:      p.ID(),
		address: crypto.PubkeyToAddress(*p.Node().Pubkey()),
		Peer:    p,
		rw:      rw,
		version: version,
		cache:   fixsizecache.New(buckets, entries, fixsizecache.HashKey),
	}
	return peer
}

func (p *Peer) Cache() *fixsizecache.Cache {
	return p.cache
}

// Close can be used to do peer related clean up, nothing for now
func (p *Peer) Close() {
	// nothing to do
}

// ID retrieves the peer's unique identifier.
func (p *Peer) ID() enode.ID {
	return p.id
}

func (p *Peer) Address() common.Address {
	return p.address
}

func (p *Peer) Send(msgcode uint64, data interface{}) error {
	return p2p.Send(p.rw, msgcode, data)
}

func (p *Peer) SendRaw(msgcode uint64, data []byte) error {
	return p2p.SendRaw(p.rw, msgcode, data)
}

// Version retrieves the peer's negoatiated `acn` protocol version.
func (p *Peer) Version() uint {
	return p.version
}

// ConsensusPeerInfo gathers and returns some `acn` protocol metadata known about a peer.
func (p *Peer) ConsensusPeerInfo() *peerInfo {
	return &peerInfo{
		Version: p.Version(),
	}
}

// bufferedGauge is Autonity's instant gauge, which go-smilo does not have: these are no-ops.
type bufferedGauge struct{}

func (bufferedGauge) Add(int64) {}
