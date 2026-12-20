package downloader

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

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
	tipNotCanonical   bool          // the fork choice did not take the header of the tip
}

func (s *orderedImport) GetCanonicalHash(number uint64) common.Hash {
	if s.tipNotCanonical && number == s.tip {
		return common.Hash{}
	}
	return s.BlockChain.GetCanonicalHash(number)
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

// orderedSync runs a snap sync from an honest peer in the order above, and returns the error of the sync.
func orderedSync(t *testing.T, tipNotCanonical bool) error {
	tester := newTester(t)
	t.Cleanup(tester.terminate)

	// The last headers have to be asked for after the others. They are held back until the head is within 48 blocks of
	// them (reorgProtThreshold): the tip of this chain (1223) is more than 48 above 1152, the last header of the
	// skeleton (6 times MaxHeaderFetch), and nothing above 1152 is imported before the headers above it are here.
	chain := testChainBase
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
		tipNotCanonical:   tipNotCanonical,
	}
	tester.downloader.blockchain, tester.downloader.lightchain = ordered, ordered

	err := tester.sync("peer", nil, SnapSync)
	select {
	case <-ordered.blockBelowWritten:
	default:
		t.Fatalf("the order of the test was not reached, sync error: %v", err)
	}
	if err == nil {
		assertOwnChain(t, tester, len(chain.blocks))
	}
	return err
}

// TestSnapSyncEndsWhileBlocksAreImported: the peer has delivered all it promised, but the head header is below the tip
// when the header download ends, because a block above the pivot was imported after the last headers were written.
// The sync took that for a stalling peer and dropped it.
func TestSnapSyncEndsWhileBlocksAreImported(t *testing.T) {
	if err := orderedSync(t, false); err != nil {
		t.Fatalf("sync with an honest peer failed: %v", err)
	}
}

// TestSnapSyncDoesNotCountHeadersWhichAreNotCanonical: the same order, but the fork choice did not take the last header
// (a header chain which drops a sealed block stays a side chain), so it does not stand for what the peer delivered.
func TestSnapSyncDoesNotCountHeadersWhichAreNotCanonical(t *testing.T) {
	if err := orderedSync(t, true); err != errStallingPeer {
		t.Fatalf("sync error: have %v, want %v", err, errStallingPeer)
	}
}
