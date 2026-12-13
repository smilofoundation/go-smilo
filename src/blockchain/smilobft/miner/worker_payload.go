package miner

import (
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// getSealingBlock builds, on top of the given parent, the block which a consensus layer asks for through the
// Engine API (go-ethereum 1.11.0): the coinbase is the fee recipient, the randomness goes into the mix digest, the
// withdrawals are the given ones. It does not touch the work of the mining agents, so it can run beside them. The
// fees are the tips of the transactions. With noTxs the block is empty.
//
// go-smilo takes the miner of the Tendermint and Sport chains through agents; this is only for the chains whose
// engine is wrapped by the beacon engine (a terminal total difficulty is set), which no existing chain is.
func (w *worker) getSealingBlock(parentHash common.Hash, timestamp uint64, coinbase common.Address, random common.Hash, withdrawals types.Withdrawals, beaconRoot *common.Hash, noTxs bool) (*types.Block, *big.Int, []*types.BlobTxSidecar, [][]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	parent := w.chain.GetBlockByHash(parentHash)
	if parent == nil {
		return nil, nil, nil, nil, fmt.Errorf("missing parent %x", parentHash)
	}
	if parent.Time() >= timestamp {
		return nil, nil, nil, nil, fmt.Errorf("invalid timestamp, parent %d given %d", parent.Time(), timestamp)
	}
	num := new(big.Int).Set(parent.Number())
	header := &types.Header{
		ParentHash: parent.Hash(),
		Number:     num.Add(num, common.Big1),
		GasLimit:   core.CalcGasLimitMin(w.chainConfig.MinGasLimit(), parent.GasUsed(), parent.GasLimit(), w.config.GasFloor, w.config.GasCeil),
		Time:       timestamp,
		Coinbase:   coinbase,
	}
	w.currentMu.Lock()
	header.Extra = w.extra
	w.currentMu.Unlock()
	// The randomness of the beacon chain
	if random != (common.Hash{}) {
		header.MixDigest = random
	}
	w.setBaseFee(header, parent)
	if err := w.engine.Prepare(w.chain, header); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to prepare header: %w", err)
	}
	// The engine may change header.Time, so the Cancun fields are set after the preparation.
	setCancunFields(w.chainConfig, header, parent.Header(), beaconRoot)
	work, err := w.makeWork(parent, header)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to create the work: %w", err)
	}
	if !noTxs {
		pending := resolvePending(w.eth.TxPool().Pending(w.pendingFilter(header)))
		txs := types.NewTransactionsByPriceAndNonce(work.signer, pending, header.BaseFee)
		work.commitTransactions(new(event.Feed), txs, w.chain, coinbase)
	}
	if _, ok := w.engine.(consensus.EpochEngine); ok && w.chainConfig.IsEpochChain() {
		return nil, nil, nil, nil, errors.New("the Engine API does not build the blocks of a Tendermint or ZBFT chain")
	}
	// The requests of the block (Prague): the header commits to them
	requests, err := setRequests(w.chain, w.chainConfig, header, work.state, work.receipts)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to collect the requests: %w", err)
	}
	block, err := w.engine.Finalize(w.chain, header, work.state, work.txs, nil, work.receipts, withdrawals)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to finalize the block: %w", err)
	}
	// Check for db errors. If anything happened during the mining or IntermediateRoot, such as a
	// weird flush or a trie node missing, bail out and do not hand out a block.
	if dbErr := work.state.Error(); dbErr != nil {
		return nil, nil, nil, nil, fmt.Errorf("state read failed while building the block: %w", dbErr)
	}
	// The fees: the tips of the transactions
	fees := new(big.Int)
	for i, tx := range work.txs {
		if i >= len(work.receipts) {
			break
		}
		tip := new(big.Int).Mul(new(big.Int).SetUint64(work.receipts[i].GasUsed), tx.EffectiveGasTipValue(header.BaseFee))
		fees.Add(fees, tip)
	}
	log.Debug("Built a sealing block for the consensus layer", "number", block.Number(), "txs", len(work.txs), "fees", fees)
	return block, fees, work.sidecars, requests, nil
}

// setBaseFee gives the header of a London chain its base fee, and the gas limit which the first London block
// has. The engines of go-smilo do not set them in Prepare; a block without a base fee on a London chain is invalid,
// and its transactions panic in the state transition.
func (w *worker) setBaseFee(header *types.Header, parent *types.Block) {
	if !w.chainConfig.IsLondon(header.Number) || header.BaseFee != nil {
		return
	}
	header.BaseFee = eip1559.CalcBaseFee(w.chainConfig, parent.Header())
	if !w.chainConfig.IsLondon(parent.Number()) {
		parentGasLimit := parent.GasLimit() * params.ElasticityMultiplier
		header.GasLimit = core.CalcGasLimitMin(w.chainConfig.MinGasLimit(), parent.GasUsed(), parentGasLimit, w.config.GasFloor, w.config.GasCeil)
	}
}
