package downloader

import (
	"errors"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
)

// refusingChain is a chain which takes no block, for the reason it is given.
type refusingChain struct {
	BlockChain
	err error
}

func (c refusingChain) InsertChain(types.Blocks) (int, error) { return 0, c.err }

// An import which is interrupted, as one is which waits for the private transaction manager when its sync is cancelled,
// is not a bad chain of the peer (which would be dropped for it).
func TestAnInterruptedImportIsNotABadChain(t *testing.T) {
	results := []*fetchResult{{Header: &types.Header{Number: big.NewInt(1)}}}
	importing := func(err error) error {
		d := &Downloader{blockchain: refusingChain{err: err}, quitCh: make(chan struct{})}
		return d.importBlockResults(results)
	}
	assert.Equal(t, errCancelContentProcessing, importing(core.ErrInsertionInterrupted))
	assert.True(t, errors.Is(importing(errors.New("bad block")), errInvalidChain))
}

// A sync which starts while the downloader is being terminated (its cancel channel is made after Terminate cancelled)
// must end at once: the node waits for it as it stops, and nothing would cancel it until a request times out.
func TestASyncOfATerminatedDownloaderEnds(t *testing.T) {
	tester := newTester(t)
	defer tester.chain.Stop()
	chain := testChainBase.shorten(MaxHeaderFetch)
	tester.newPeer("peer", eth.ETH68, chain.blocks[1:])
	tester.downloader.Terminate()

	assert.Equal(t, errCanceled, tester.sync("peer", nil, FullSync))
}
