package backend

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A header which has a field of the Cancun fork on a chain which has no such fork is refused.
func TestVerifyHeaderRefusesCancunFieldsBeforeTheFork(t *testing.T) {
	chain, engine := newBlockChain(1)
	block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	require.NoError(t, err)
	header := block.Header()
	excess := uint64(0)
	header.ExcessBlobGas = &excess
	err = engine.VerifyHeader(chain, header, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid excessBlobGas")
}
