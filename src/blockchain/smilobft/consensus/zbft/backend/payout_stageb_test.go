package backend

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// On a stage B chain the key of a seat has no staker, so a block has no payout address to check: the fees go to the pool of the term.
// On a chain with stakers a signed block whose signer is no key of a staker is refused.
func TestCheckPayoutStageB(t *testing.T) {
	signed := &types.Header{Number: big.NewInt(5), ProposerSeal: []byte{1, 2, 3}}
	b := &Backend{zbft: &params.ZBFTConfig{TermLength: 100, TermFreeze: 10, StageB: &params.ZBFTStageB{}}}
	require.NoError(t, b.checkPayout(signed, nil), "stage B: no payout to check")
	a := &Backend{zbft: &params.ZBFTConfig{TermLength: 100, TermFreeze: 10}}
	require.Error(t, a.checkPayout(signed, nil), "stage A: the signature must be of a key with a staker")
	require.NoError(t, a.checkPayout(&types.Header{Number: big.NewInt(5)}, nil), "an unsigned block is not checked")
}
