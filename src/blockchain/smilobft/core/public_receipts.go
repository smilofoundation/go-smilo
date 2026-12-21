package core

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
)

// PublicReceipts are the receipts of a block which its header commits to, as a node gives them to a peer which syncs them.
//
// A party of a private transaction stores the receipt of its own run in place of the public one (mergeReceipts): status,
// logs and bloom of what it executed on its private state, which only the parties have. The header commits to the public
// receipt of such a transaction, which says it succeeded and has no logs, so a peer which checks what it receives against
// the header refuses the receipts of a party and drops it (#295).
//
// The result is a copy: the receipts which a node holds are shared and are the party's own view. The block's receipts are
// returned as they hash to the header, so a block without private transactions, or of a non party, costs nothing but the
// check; else the receipt of each private transaction is replaced by the public one and used only if they hash to the
// header. nil, which a handler takes for a block it does not have, is returned when that is not so: a node never serves
// receipts which do not match the header. That is the case before Byzantium, where the receipt of a transaction has the
// public state root, which is not kept for a private transaction.
//
// The types come from the transactions: the receipts which a database holds have none.
func PublicReceipts(config *params.ChainConfig, header *types.Header, txs types.Transactions, receipts types.Receipts) types.Receipts {
	private := false
	if config.IsSmilo {
		for _, tx := range txs {
			if tx.IsPrivate() {
				private = true
				break
			}
		}
	}
	if !private {
		return receipts
	}
	if len(receipts) != len(txs) {
		return nil
	}
	own := make(types.Receipts, len(receipts))
	for i, r := range receipts {
		c := *r
		c.Type = txs[i].Type()
		own[i] = &c
	}
	if types.DeriveSha(own, trie.NewStackTrie(nil)) == header.ReceiptHash {
		return own // a node which is no party: what it holds is public
	}
	if !config.IsByzantium(header.Number) {
		return nil
	}
	for i, tx := range txs {
		if tx.IsPrivate() {
			own[i].Status = types.ReceiptStatusSuccessful
			own[i].Logs = []*types.Log{}
			own[i].Bloom = types.Bloom{}
		}
	}
	if types.DeriveSha(own, trie.NewStackTrie(nil)) != header.ReceiptHash {
		return nil
	}
	return own
}

// GetPublicReceiptsByHash is GetReceiptsByHash for what leaves the node: the receipts which the header of the block commits to
// (see PublicReceipts). nil for a block which has none or whose receipts it cannot prove.
func (bc *BlockChain) GetPublicReceiptsByHash(hash common.Hash) types.Receipts {
	receipts := bc.GetReceiptsByHash(hash)
	if receipts == nil || !bc.chainConfig.IsSmilo {
		return receipts
	}
	header := bc.GetHeaderByHash(hash)
	body := bc.GetBody(hash)
	if header == nil || body == nil {
		return nil
	}
	return PublicReceipts(bc.chainConfig, header, body.Transactions, receipts)
}

// ServedRawReceipts is what a light server answers for a block, read from the database as it is (the receipts there have no type and no
// derived fields): the receipts of the header, or false for a block which it must not answer (unknown, a body missing, receipts it cannot
// prove). A block without receipts which the header says are empty is answered with none.
func ServedRawReceipts(db ethdb.Reader, config *params.ChainConfig, header *types.Header, hash common.Hash, number uint64) (types.Receipts, bool) {
	results := rawdb.ReadRawReceipts(db, hash, number)
	if results == nil {
		return nil, header != nil && header.ReceiptHash == types.EmptyRootHash
	}
	if config.IsSmilo {
		body := rawdb.ReadBody(db, hash, number)
		if header == nil || body == nil {
			return nil, false
		}
		if results = PublicReceipts(config, header, body.Transactions, results); results == nil {
			return nil, false
		}
	}
	return results, true
}
