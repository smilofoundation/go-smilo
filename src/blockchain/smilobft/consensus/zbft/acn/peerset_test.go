package acn

import (
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/acn/protocol"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

func newTestPeer(t *testing.T) (*protocol.Peer, common.Address) {
	t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	node := enode.NewV4(&key.PublicKey, net.ParseIP("127.0.0.1"), 30303, 30303)
	rw, _ := p2p.MsgPipe()
	return protocol.NewPeer(protocol.ACNv1, p2p.NewPeerWithNode(node, "peer", nil), rw), crypto.PubkeyToAddress(key.PublicKey)
}

// The peers of the consensus network are found by the address of the validator, which is the address of its node key.
func TestPeerSet(t *testing.T) {
	ps := newPeerSet()
	first, firstAddress := newTestPeer(t)
	second, secondAddress := newTestPeer(t)

	require.NoError(t, ps.register(first))
	require.NoError(t, ps.register(second))
	require.Equal(t, errPeerAlreadyRegistered, ps.register(first))
	found, ok := ps.peer(firstAddress)
	require.True(t, ok)
	require.Equal(t, first, found)
	found, ok = ps.peerByID(first.ID())
	require.True(t, ok)
	require.Equal(t, first, found)

	peers := ps.find([]common.Address{firstAddress, {0xff}})
	require.Len(t, peers, 1)
	require.Contains(t, peers, firstAddress)

	require.NoError(t, ps.unregister(first))
	require.Equal(t, errPeerNotRegistered, ps.unregister(first))
	require.Empty(t, ps.find([]common.Address{firstAddress}))
	require.Len(t, ps.find([]common.Address{secondAddress}), 1)

	ps.close()
	third, _ := newTestPeer(t)
	require.Equal(t, errPeerSetClosed, ps.register(third))
}
