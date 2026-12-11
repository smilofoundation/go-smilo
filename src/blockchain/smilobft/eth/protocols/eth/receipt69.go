package eth

import (
	"bytes"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// receipt69 is a receipt on the wire of eth/69 (EIP-7642): the consensus encoding without the bloom, which the
// receiver computes from the logs, and with the transaction type as a field instead of a prefix byte:
//
//	[txType, postStateOrStatus, cumulativeGasUsed, logs]
type receipt69 struct {
	TxType            uint8
	PostStateOrStatus []byte
	CumulativeGasUsed uint64
	Logs              []*types.Log
}

var (
	status69Success = []byte{0x01}
	status69Failed  = []byte{}
)

// newReceipt69 is the wire form of a receipt of the chain.
func newReceipt69(r *types.Receipt) *receipt69 {
	out := &receipt69{TxType: r.Type, CumulativeGasUsed: r.CumulativeGasUsed, Logs: r.Logs}
	switch {
	case len(r.PostState) != 0:
		out.PostStateOrStatus = r.PostState
	case r.Status == types.ReceiptStatusSuccessful:
		out.PostStateOrStatus = status69Success
	default:
		out.PostStateOrStatus = status69Failed
	}
	return out
}

// receipt returns the receipt of the wire form, with its bloom computed from the logs. The receipts root of the block
// is derived from the result and compared with the header by the downloader, so a wrong receipt does not pass.
func (r *receipt69) receipt() (*types.Receipt, error) {
	if r.TxType > 0x7f {
		return nil, fmt.Errorf("invalid transaction type %d", r.TxType)
	}
	out := &types.Receipt{Type: r.TxType, CumulativeGasUsed: r.CumulativeGasUsed, Logs: r.Logs}
	switch {
	case bytes.Equal(r.PostStateOrStatus, status69Success):
		out.Status = types.ReceiptStatusSuccessful
	case len(r.PostStateOrStatus) == 0:
		out.Status = types.ReceiptStatusFailed
	case len(r.PostStateOrStatus) == len(common.Hash{}):
		out.PostState = common.CopyBytes(r.PostStateOrStatus)
	default:
		return nil, fmt.Errorf("invalid receipt status %x", r.PostStateOrStatus)
	}
	out.Bloom = types.CreateBloom(out)
	return out, nil
}

// encodeReceipts69 encodes the receipts of one block for a peer of eth/69.
func encodeReceipts69(receipts types.Receipts) (rlp.RawValue, error) {
	wire := make([]*receipt69, len(receipts))
	for i, r := range receipts {
		wire[i] = newReceipt69(r)
	}
	return rlp.EncodeToBytes(wire)
}

// receiptsOf69 turns the receipts of a response of eth/69 into the ones the downloader takes.
func receiptsOf69(wire [][]*receipt69) (ReceiptsResponse, error) {
	out := make(ReceiptsResponse, len(wire))
	for i, block := range wire {
		out[i] = make([]*types.Receipt, len(block))
		for j, r := range block {
			receipt, err := r.receipt()
			if err != nil {
				return nil, fmt.Errorf("block %d receipt %d: %w", i, j, err)
			}
			out[i][j] = receipt
		}
	}
	return out, nil
}
