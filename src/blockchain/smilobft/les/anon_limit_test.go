package les

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/light"
	"go-smilo/src/blockchain/smilobft/params"
)

type anonStubPool struct {
	answer func() error
	added  []common.Hash
}

func (p *anonStubPool) Add(txs []*types.Transaction, local, sync bool) []error {
	errs := make([]error, len(txs))
	for i, tx := range txs {
		errs[i] = p.answer()
		if errs[i] == nil {
			p.added = append(p.added, tx.Hash())
		}
	}
	return errs
}
func (p *anonStubPool) Status(hash common.Hash) txpool.TxStatus {
	for _, h := range p.added {
		if h == hash {
			return txpool.TxStatusPending
		}
	}
	return txpool.TxStatusUnknown
}

// A light client of a stage B chain has the rate and the score of the peers for anonymous operations, as a peer of the eth protocol has:
// the operation past its bucket is not given to the pool, and a client whose proofs fail too often is dropped.
func TestLightServerLimitsAnonymousOperations(t *testing.T) {
	server, tearDown := newServerEnv(t, 0, 2, nil)
	defer tearDown()
	server.pm.addTxsSync = true
	cfg := *params.TestChainConfig
	cfg.ZBFT = &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}
	server.pm.chainConfig = &cfg
	server.pm.anonLimit = txpool.NewAnonLimiter(txpool.AnonPolicy{Burst: 2, PerSecond: 0.0001, StrikeLimit: 1, StrikeLeak: 0.0001, Keep: time.Minute, MaxPeers: 8}, nil)
	pool := &anonStubPool{answer: func() error { return nil }}
	server.pm.txpool = pool

	mk := func(n uint64, data []byte) *types.Transaction {
		return types.NewTx(&types.LegacyTx{Nonce: n, Gas: 3_000_000, GasPrice: big.NewInt(1), To: &params.ZBFTStakingAddress, Data: data})
	}
	txs := types.Transactions{mk(0, []byte{0x11, 1}), mk(1, []byte{0x11, 1}), mk(2, []byte{0x11, 1}), mk(3, []byte{0x10, 1})}
	cost := server.tPeer.GetRequestCost(SendTxV2Msg, len(txs))
	sendRequest(server.tPeer.app, SendTxV2Msg, 1, cost, txs)
	want := []light.TxStatus{{Status: txpool.TxStatusPending}, {Status: txpool.TxStatusPending}, {Status: txpool.TxStatusUnknown, Error: errAnonRate.Error()}, {Status: txpool.TxStatusPending}}
	if err := expectResponse(server.tPeer.app, TxStatusMsg, 1, testBufLimit, want); err != nil {
		t.Fatalf("the third anonymous operation is past the bucket, the deposit is no anonymous operation: %v", err)
	}
	if len(pool.added) != 3 {
		t.Fatalf("the pool got %d transactions, want 3", len(pool.added))
	}
}

// Proofs which the pool refuses are strikes: a light client over the limit is disconnected.
func TestLightServerDropsAClientWithBadProofs(t *testing.T) {
	server, tearDown := newServerEnv(t, 0, 2, nil)
	defer tearDown()
	server.pm.addTxsSync = true
	cfg := *params.TestChainConfig
	cfg.ZBFT = &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}
	server.pm.chainConfig = &cfg
	server.pm.anonLimit = txpool.NewAnonLimiter(txpool.AnonPolicy{Burst: 100, PerSecond: 100, StrikeLimit: 2, StrikeLeak: 0.0001, Keep: time.Minute, MaxPeers: 8}, nil)
	server.pm.txpool = &anonStubPool{answer: func() error { return txpool.ErrAnonProof }}
	// the handshake registers the peer after newServerEnv returns: wait for it, or the drop below is not observable
	for i := 0; server.pm.peers.Peer(server.tPeer.id) == nil; i++ {
		if i == 250 {
			t.Fatal("the test peer is not connected")
		}
		time.Sleep(20 * time.Millisecond)
	}
	txs := types.Transactions{}
	for n := uint64(0); n < 4; n++ {
		txs = append(txs, types.NewTx(&types.LegacyTx{Nonce: n, Gas: 3_000_000, GasPrice: big.NewInt(1), To: &params.ZBFTStakingAddress, Data: []byte{0x11, 1}}))
	}
	cost := server.tPeer.GetRequestCost(SendTxV2Msg, len(txs))
	sendRequest(server.tPeer.app, SendTxV2Msg, 1, cost, txs)
	for i := 0; i < 100; i++ {
		if server.pm.peers.Peer(server.tPeer.id) == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the light client with three failed proofs (limit 2) was not disconnected")
}
