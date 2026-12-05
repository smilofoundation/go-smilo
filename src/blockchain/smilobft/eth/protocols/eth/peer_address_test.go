// Copyright 2021 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package eth

import (
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// The consensus engine takes the sender of a message from the address of its node: the peer
// computes it once, when it is made.
func TestPeerAddressIsTheAddressOfItsNode(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	node := enode.NewV4(&key.PublicKey, net.IP{127, 0, 0, 1}, 30303, 30303)
	rw, _ := p2p.MsgPipe()
	defer rw.Close()
	peer := NewPeer(ETH66, p2p.NewPeerWithNode(node, "test", nil), rw, nil)
	defer peer.Close()

	addr, ok := peer.Address()
	if !ok {
		t.Fatal("no address for a node with a public key")
	}
	if want := crypto.PubkeyToAddress(key.PublicKey); addr != want {
		t.Errorf("address: have %x, want %x", addr, want)
	}
}

// A node with no public key in its record has no address, the engine's messages from it are refused.
func TestPeerWithoutPublicKeyHasNoAddress(t *testing.T) {
	rw, _ := p2p.MsgPipe()
	defer rw.Close()
	peer := NewPeer(ETH66, p2p.NewPeer(enode.ID{1}, "test", nil), rw, nil)
	defer peer.Close()
	if _, ok := peer.Address(); ok {
		t.Error("a node with no public key has an address")
	}
}
