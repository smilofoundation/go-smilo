package miner

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// On a ZBFT chain the transactions are executed with the coinbase of the header (the payout the engine set), as the nodes which verify
// the block do; on the other chains with the coinbase of the miner.
func TestFeeRecipient(t *testing.T) {
	etherbase, payout := common.Address{1}, common.Address{2}
	header := &types.Header{Coinbase: payout}

	zbft := &worker{coinbase: etherbase, chainConfig: &params.ChainConfig{ZBFT: &params.ZBFTConfig{}}}
	if got := zbft.feeRecipient(header); got != payout {
		t.Fatalf("zbft: the fees go to %x, want the coinbase of the header %x", got, payout)
	}
	if got := zbft.feeRecipient(nil); got != etherbase {
		t.Fatalf("zbft without a header: %x", got)
	}
	other := &worker{coinbase: etherbase, chainConfig: &params.ChainConfig{}}
	if got := other.feeRecipient(header); got != etherbase {
		t.Fatalf("another chain: the fees go to %x, want the etherbase %x", got, etherbase)
	}
}
