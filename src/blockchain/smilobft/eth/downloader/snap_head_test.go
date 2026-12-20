package downloader

import (
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
)

// orderedImport forces one order of two fetchers of a snap sync which run side by side: the last headers are written,
// then a block below them is imported, then the header download ends.
type orderedImport struct {
	BlockChain
	t                 *testing.T
	tip, below        uint64        // the last block of the peer, and the block which is imported after its header
	headersAtTip      chan struct{} // closed when the header of the tip is written
	blockBelowWritten chan struct{} // closed when the block `below` is imported
}

func (s *orderedImport) wait(c chan struct{}, what string) {
	select {
	case <-c:
	case <-time.After(30 * time.Second):
		s.t.Errorf("the order of the test was not reached: %s", what)
	}
}

func (s *orderedImport) InsertHeaderChain(headers []*types.Header, checkFreq int) (int, error) {
	n, err := s.BlockChain.InsertHeaderChain(headers, checkFreq)
	if err == nil && headers[len(headers)-1].Number.Uint64() == s.tip {
		close(s.headersAtTip)
		s.wait(s.blockBelowWritten, "no block was imported after the last headers")
	}
	return n, err
}

// InsertChain imports one block at a time, so that the order does not depend on how the blocks are batched.
func (s *orderedImport) InsertChain(blocks types.Blocks) (int, error) {
	for i := range blocks {
		below := blocks[i].NumberU64() == s.below
		if below {
			s.wait(s.headersAtTip, "the last headers were not written")
		}
		_, err := s.BlockChain.InsertChain(blocks[i : i+1])
		if below {
			close(s.blockBelowWritten)
		}
		if err != nil {
			return i, err
		}
	}
	return len(blocks), nil
}

// TestSnapSyncEndsWhileBlocksAreImported: the peer has delivered all it promised, but the head header is below the tip
// when the header download ends, because a block above the pivot was imported after the last headers were written.
// The sync took that for a stalling peer and dropped it.
func TestSnapSyncEndsWhileBlocksAreImported(t *testing.T) {
	tester := newTester(t)
	defer tester.terminate()

	chain := testChainBase.shorten(blockCacheMaxItems - 15)
	tester.newPeer("peer", eth.ETH68, chain.blocks[1:])
	tip := uint64(len(chain.blocks) - 1)
	ordered := &orderedImport{
		BlockChain: tester.chain,
		t:          t,
		tip:        tip,
		// above the pivot, and near enough to the tip for the last headers to be asked for
		below:             tip - 20,
		headersAtTip:      make(chan struct{}),
		blockBelowWritten: make(chan struct{}),
	}
	tester.downloader.blockchain, tester.downloader.lightchain = ordered, ordered

	if err := tester.sync("peer", nil, SnapSync); err != nil {
		t.Fatalf("sync with an honest peer failed: %v", err)
	}
	select {
	case <-ordered.blockBelowWritten:
	default:
		t.Fatal("the order of the test was not reached")
	}
	assertOwnChain(t, tester, len(chain.blocks))
}
