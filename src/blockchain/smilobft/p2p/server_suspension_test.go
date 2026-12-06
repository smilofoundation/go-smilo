package p2p

import (
	"errors"
	"github.com/ethereum/go-ethereum/common/mclock"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

func newSuspensionTestServer(t *testing.T) *Server {
	t.Helper()
	db, err := enode.OpenDB("")
	require.NoError(t, err)
	t.Cleanup(db.Close)
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	return &Server{
		Config:    Config{MaxPeers: 10, PrivateKey: key, clock: mclock.System{}},
		localnode: enode.NewLocalNode(db, key),
	}
}

func newRemoteConn(t *testing.T) (*conn, *enode.Node) {
	t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	node := enode.NewV4(&key.PublicKey, nil, 30303, 30303)
	return &conn{flags: inboundConn, node: node}, node
}

// A peer which broke the protocol (Autonity 0.14.0) is suspended for the number of blocks its error asks for: the
// connection is refused, whoever dials, until the chain has passed that block.
func TestProtocolErrorSuspendsThePeer(t *testing.T) {
	srv := newSuspensionTestServer(t)
	c, node := newRemoteConn(t)
	srv.SetCurrentBlockNumber(100)
	require.NoError(t, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, c))

	srv.processPeerSuspension(peerDrop{Peer: NewPeerWithNode(node, "remote", nil), err: &ProtocolError{
		Suspension: func() uint64 { return 30 }, Code: 1, Message: "invalid message",
	}})

	require.Equal(t, DiscSuspended, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, c))
	srv.SetCurrentBlockNumber(130) // the block it is suspended until
	require.Equal(t, DiscSuspended, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, c))
	srv.SetCurrentBlockNumber(131)
	require.NoError(t, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, c))
}

// The peers which sent a message the p2p layer could not decode are suspended for the default span, the others
// (a closed connection, a timeout) are not.
func TestOnlyInvalidMessagesSuspendThePeer(t *testing.T) {
	srv := newSuspensionTestServer(t)
	srv.SetCurrentBlockNumber(10)
	invalid, invalidNode := newRemoteConn(t)
	closed, closedNode := newRemoteConn(t)

	srv.processPeerSuspension(peerDrop{Peer: NewPeerWithNode(invalidNode, "invalid", nil), err: newPeerError(errInvalidMsg, "bad")})
	srv.processPeerSuspension(peerDrop{Peer: NewPeerWithNode(closedNode, "closed", nil), err: errors.New("EOF")})
	srv.processPeerSuspension(peerDrop{Peer: NewPeerWithNode(closedNode, "closed", nil), err: newPeerError(errPermissionDenied, "not permissioned")})

	require.Equal(t, DiscSuspended, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, invalid))
	require.NoError(t, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, closed))
	srv.SetCurrentBlockNumber(10 + p2pErrorSuspensionSpan + 1)
	require.NoError(t, srv.postHandshakeChecks(map[enode.ID]*Peer{}, 0, invalid))
}
