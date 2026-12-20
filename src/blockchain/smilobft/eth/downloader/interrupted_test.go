package downloader

import (
	"errors"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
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
