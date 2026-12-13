package backend

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

func evidenceData(t *testing.T, seal common.Address, height uint64) hexutil.Bytes {
	st := func(v byte) staking.Statement {
		return staking.Statement{Code: message.PrevoteCode, Height: height, Round: 0, Value: common.Hash{v}, Sig: make([]byte, 96)}
	}
	raw, err := staking.EncodeEvidence(staking.EvidenceFor(seal, st(1), st(2)))
	require.NoError(t, err)
	return append([]byte{0x05}, raw...)
}

// The evidence the core found is sent once each, as the data of a transaction to the staking account; a send which failed is tried at the
// next round; without a sender (a node with no account) nothing is sent.
func TestFoundEvidenceIsSentOnce(t *testing.T) {
	chain, sb := newBlockChain(1)
	defer chain.Stop()
	sb.coreRunning.Store(true)
	a, b := evidenceData(t, common.Address{1}, 5), evidenceData(t, common.Address{2}, 5)

	var sent int32
	var fail atomic.Bool
	var last [][]byte
	sender := func(data []byte) error {
		if fail.Load() {
			return errors.New("the pool is full")
		}
		atomic.AddInt32(&sent, 1)
		last = append(last, append([]byte(nil), data...))
		return nil
	}
	// no sender: nothing
	sb.sendFoundEvidence([]hexutil.Bytes{a, b})
	require.Equal(t, int32(0), atomic.LoadInt32(&sent))

	sb.SetEvidenceSender(sender)
	fail.Store(true)
	sb.sendFoundEvidence([]hexutil.Bytes{a, b})
	require.Equal(t, int32(0), atomic.LoadInt32(&sent), "the sends failed")
	fail.Store(false)
	sb.sendFoundEvidence([]hexutil.Bytes{a, b})
	require.Equal(t, int32(2), atomic.LoadInt32(&sent), "tried again, and sent")
	require.Equal(t, []byte(a), last[0])
	require.Equal(t, byte(0x05), last[0][0], "the operation of the evidence")
	sb.sendFoundEvidence([]hexutil.Bytes{a, b})
	require.Equal(t, int32(2), atomic.LoadInt32(&sent), "each once")
	// new evidence is sent
	c := evidenceData(t, common.Address{3}, 6)
	sb.sendFoundEvidence([]hexutil.Bytes{a, c})
	require.Equal(t, int32(3), atomic.LoadInt32(&sent))
	// the key which is guilty on the chain already is not accused again (somebody was first)
	d := evidenceData(t, common.Address{5}, 8)
	sb.guiltyHook = func(seal common.Address) bool { return seal == (common.Address{5}) }
	sb.sendFoundEvidence([]hexutil.Bytes{d})
	require.Equal(t, int32(3), atomic.LoadInt32(&sent))
	sb.guiltyHook = nil
	// data which is not evidence is not sent
	sb.sendFoundEvidence([]hexutil.Bytes{{0x05}, {0x05, 1, 2, 3}})
	require.Equal(t, int32(3), atomic.LoadInt32(&sent))
	// a node whose core is not running sends nothing
	sb.coreRunning.Store(false)
	sb.sendFoundEvidence([]hexutil.Bytes{evidenceData(t, common.Address{4}, 7)})
	require.Equal(t, int32(3), atomic.LoadInt32(&sent))
}
