package eth

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// messageEngine is an engine which gossips over p2p like Sport, SportDAO and Istanbul: it has a capability of its
// own, and receives and sends the message code 0x11.
type messageEngine struct {
	consensus.Engine
	name     string
	codes    uint64
	received chan p2pCode
}

type p2pCode struct {
	addr common.Address
	code uint64
}

func (e *messageEngine) ProtocolOld() consensus.Protocol {
	return consensus.IstanbulProtocol
}
func (e *messageEngine) Protocol() (string, uint64) { return e.name, e.codes }
func (e *messageEngine) NewChainHead() error        { return nil }
func (e *messageEngine) SetBroadcaster(consensus.Broadcaster) {
}
func (e *messageEngine) SetEnqueuer(consensus.Enqueuer) {}
func (e *messageEngine) HandleMsg(addr common.Address, msg p2p.Msg, _ chan<- error) (bool, error) {
	if msg.Code != engineMsgBase {
		return false, nil
	}
	e.received <- p2pCode{addr, msg.Code}
	return true, nil
}

func newMessageEngine(name string, codes uint64) *messageEngine {
	return &messageEngine{Engine: ethash.NewFaker(), name: name, codes: codes, received: make(chan p2pCode, 8)}
}

// A message engine has a capability next to eth, and eth stays the plain eth/68 of go-ethereum: the name "eth" and 17
// codes, so a go-ethereum node shares eth and snap with it. An engine without codes (Tendermint) has none.
func TestEngineHasItsOwnCapability(t *testing.T) {
	backend := newTestBackend(1)
	defer backend.close()

	for _, test := range []struct {
		name  string
		codes uint64
		extra int
	}{
		{"istanbul", 1, 1},
		{"tendermint", 0, 0},
	} {
		db := rawdb.NewMemoryDatabase()
		(&core.Genesis{Config: params.TestChainConfig}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		engine := newMessageEngine(test.name, test.codes)
		chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, engine, vm.Config{}, nil, nil, nil, nil)
		require.NoError(t, err)
		backend.chain = chain

		protocols := MakeProtocols(backend, 1, nil)
		// eth, the receipts in parts, and the capability of the engine
		require.Len(t, protocols, len(ProtocolVersions)+1+test.extra, test.name)
		assert.Equal(t, partsProtocolName, protocols[len(ProtocolVersions)].Name, test.name)
		for _, protocol := range protocols[:len(ProtocolVersions)] {
			assert.Equal(t, "eth", protocol.Name)
			assert.Equal(t, protocolLengths[protocol.Version], protocol.Length, "version %d", protocol.Version)
		}
		if test.extra == 1 {
			assert.Equal(t, "istanbul", protocols[len(protocols)-1].Name)
			assert.Equal(t, uint64(1), protocols[len(protocols)-1].Length)
		}
		chain.Stop()
	}
}

// The engine sends and handles the code 0x11, which is code 0 of its capability on the wire; the eth messages stay on
// the eth connection; a peer without the capability gets an error and not a message.
func TestEngineChannel(t *testing.T) {
	var (
		link    = newEngineLink()
		engine  = newMessageEngine("istanbul", 1)
		address = common.Address{1}
		id      = enode.ID{7}
	)
	ethRW, ethRemote := p2p.MsgPipe()
	defer ethRW.Close()
	defer ethRemote.Close()
	chanRW, chanRemote := p2p.MsgPipe()
	defer chanRW.Close()
	defer chanRemote.Close()

	p2pPeer := p2p.NewPeer(id, "test", nil)
	peer := NewPeer(ETH68, p2pPeer, ethRW, nil)
	peer.address, peer.hasAddress = address, true
	defer peer.Close()

	// no channel yet
	assert.Equal(t, errNoEngineChannel, peer.Send(engineMsgBase, []uint{1}))
	assert.Equal(t, errNoEngineChannel, peer.SendRaw(engineMsgBase, []byte{0xc0}))

	// the channel starts before the eth peer: it waits for it
	done := make(chan error, 1)
	go func() { done <- link.run(engine, p2pPeer, chanRW) }()
	time.Sleep(50 * time.Millisecond)
	detach := link.attachPeer(peer)

	// a message of the engine goes out as code 0 of the capability
	go func() { assert.NoError(t, peer.Send(engineMsgBase, []uint{1})) }()
	msg, err := chanRemote.ReadMsg()
	require.NoError(t, err)
	assert.Equal(t, uint64(0), msg.Code)
	msg.Discard()

	// an eth message does not
	go func() { assert.NoError(t, peer.Send(GetBlockHeadersMsg, []uint{1})) }()
	msg, err = ethRemote.ReadMsg()
	require.NoError(t, err)
	assert.Equal(t, uint64(GetBlockHeadersMsg), msg.Code)
	msg.Discard()

	// a message from the remote reaches the engine as code 0x11, from the address of the peer
	go func() { assert.NoError(t, p2p.Send(chanRemote, 0, []uint{1})) }()
	select {
	case got := <-engine.received:
		assert.Equal(t, p2pCode{address, engineMsgBase}, got)
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not get the message")
	}

	// the channel goes with its peer
	detach()
	chanRemote.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the channel did not end")
	}
	assert.Equal(t, errNoEngineChannel, peer.Send(engineMsgBase, []uint{1}))
	assert.Empty(t, link.slots)
}

// The channel of a connection whose eth peer never starts (a failed handshake) ends when the peer goes.
func TestEngineChannelEndsWithoutPeer(t *testing.T) {
	link := newEngineLink()
	engine := newMessageEngine("istanbul", 1)
	chanRW, chanRemote := p2p.MsgPipe()
	defer chanRW.Close()
	defer chanRemote.Close()
	ethRW, ethRemote := p2p.MsgPipe()
	defer ethRW.Close()
	defer ethRemote.Close()

	p2pPeer := p2p.NewPeer(enode.ID{9}, "test", nil)
	done := make(chan error, 1)
	go func() { done <- link.run(engine, p2pPeer, chanRW) }()
	time.Sleep(50 * time.Millisecond)

	// the eth peer starts and ends at once
	peer := NewPeer(ETH68, p2pPeer, ethRW, nil)
	defer peer.Close()
	link.attachPeer(peer)()

	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the channel did not end")
	}
}
