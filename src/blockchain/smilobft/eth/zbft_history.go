package eth

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

// zbftRecentHeaders is how many of the newest canonical headers a ZBFT node must have: the rules of the accusation read the hash of a
// block at most three quarters of `accountability-range` old (the range is at most 256, see params.MaxAccountabilityRange), and a block
// whose hash a node does not have is checked differently on that node than on the others (the hash is the zero hash, and the
// "committed" check is skipped): a state difference. The start check asks for the 256 the config allows.
const zbftRecentHeaders = params.MaxAccountabilityRange

// checkZBFTHistory refuses to start a ZBFT node whose chain database does not hold the headers the chain needs:
//
//   - no header of the chain was removed from its start (the tail of the chain freezer is 0). A node which prunes the old history (the
//     history modes of go-ethereum are not taken in this tree, and a database pruned by another program is one) can not serve the
//     headers of a sync from the genesis, which carry the committees;
//   - the newest 256 canonical headers are there (the rules of the accusation, above);
//   - the epoch header of every epoch, from the genesis to the head, is there: the committee of an old height is in the header of its
//     epoch (core.HeaderChain.EpochByHeight), and the epoch of a ZBFT chain has a fixed length, so these are the blocks k times the
//     period. This is also what finds a hole which `geth db delete` leaves; a hole in the other headers is not looked for (a chain of
//     millions of blocks would take longer than the start can).
//
// A chain which is not ZBFT is not checked. A new chain (no head header) passes. It reads the existence of the headers, not their
// content, so it takes a moment even for a chain of years (one read for each epoch).
func checkZBFTHistory(db ethdb.Database, config *params.ChainConfig) error {
	if config == nil || config.ZBFT == nil {
		return nil
	}
	if tail, err := db.Tail(); err == nil && tail > 0 {
		return fmt.Errorf("the chain freezer of a ZBFT chain starts at block %d: the headers below it were removed, and the chain needs them (the committee of every epoch is in the header of its epoch): restore the database or sync it again from the genesis (a node does not repair a hole in the headers of such a chain)", tail)
	}
	head := rawdb.ReadHeadHeaderHash(db)
	if head == (common.Hash{}) {
		return nil
	}
	headNumber, ok := rawdb.ReadHeaderNumber(db, head)
	if !ok {
		return fmt.Errorf("the head header %s of the database has no block number", head)
	}
	have := func(number uint64) error {
		hash := rawdb.ReadCanonicalHash(db, number)
		if hash == (common.Hash{}) || !rawdb.HasHeader(db, hash, number) {
			return fmt.Errorf("the header of block %d is missing from the database of a ZBFT chain (head %d): the chain needs the newest %d headers and the header of every epoch; sync again from the genesis", number, headNumber, zbftRecentHeaders)
		}
		return nil
	}
	low := uint64(0)
	if headNumber > zbftRecentHeaders {
		low = headNumber - zbftRecentHeaders
	}
	for n := low; n <= headNumber; n++ {
		if err := have(n); err != nil {
			return err
		}
	}
	period := config.ZBFT.EpochPeriod
	if period == 0 {
		period = core.DefaultZBFTEpochPeriod
	}
	for n := uint64(0); n <= headNumber; n += period {
		if err := have(n); err != nil {
			return err
		}
	}
	// the head epoch header the header chain starts from: if its header is missing the header chain would start from the genesis epoch
	// without a word (and refuse the heights beyond it)
	if epoch := rawdb.ReadEpochHeaderHash(db); epoch != (common.Hash{}) {
		number, ok := rawdb.ReadHeaderNumber(db, epoch)
		if !ok || !rawdb.HasHeader(db, epoch, number) {
			return fmt.Errorf("the head epoch header %s is missing from the database of a ZBFT chain (head %d): sync again from the genesis", epoch, headNumber)
		}
	}
	return nil
}
