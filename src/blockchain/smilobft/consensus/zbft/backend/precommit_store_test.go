package backend

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
)

// A chain which measures the participation of its keys keeps the precommits it sees (the activity proof of a header is made of them); a
// chain which does not keeps nothing; only precommits are kept; a round out of the bounds of the store is dropped, not a panic; the
// store is cleaned of the old heights.
func TestRecordPrecommitKeepsThePrecommitsOfAMeasuringChain(t *testing.T) {
	require.NoError(t, committee.Enrich())
	mc := fromCommittee(committee)
	precommit := func(h uint64, r int64, i int) *message.Precommit {
		return message.NewPrecommit(r, h, common.Hash{1}, mc[i].Sign, &committee.Members[i], committee.Len())
	}
	value := func(sb *Backend, h uint64) int {
		return len(sb.MsgStore.GetPrecommits(h, nil))
	}

	off := &Backend{MsgStore: core.NewMsgStore(), logger: log.Root()}
	off.recordPrecommit(precommit(10, 0, 0))
	require.Equal(t, 0, value(off, 10), "a chain which does not measure keeps nothing")

	sb := &Backend{MsgStore: core.NewMsgStore(), logger: log.Root()}
	sb.measure.Store(true)
	sb.recordPrecommit(precommit(10, 0, 0))
	sb.recordPrecommit(precommit(10, 0, 1))
	require.Equal(t, 2, value(sb, 10))
	sb.recordPrecommit(message.NewPrevote(0, 10, common.Hash{1}, mc[0].Sign, &committee.Members[0], committee.Len()))
	require.Equal(t, 0, len(sb.MsgStore.GetPrevotes(10, nil)), "only precommits")
	sb.recordPrecommit(precommit(11, constants.MaxRound+1, 0))
	require.Equal(t, 0, value(sb, 11), "a round out of the bounds of the store is dropped")

	// the old heights are deleted every proofGCInterval heights
	sb.recordPrecommit(precommit(20, 0, 0))
	require.Equal(t, 1, value(sb, 20))
	h := uint64(proofKeepHeights + proofGCInterval*2)
	h -= h % proofGCInterval
	sb.recordPrecommit(precommit(h, 0, 0))
	require.Equal(t, 0, value(sb, 10), "older than the window: deleted")
	require.Equal(t, 0, value(sb, 20))
	require.Equal(t, 1, value(sb, h))
}
