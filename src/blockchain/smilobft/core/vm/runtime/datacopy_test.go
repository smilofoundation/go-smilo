package runtime

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The identity precompile (0x04) returns its input, which is a slice of the memory of the
// caller. When the output area of the call overlaps the input area, shifted, copying the
// return data into memory shifts the data in the slice which is returned too, and RETURNDATA
// is wrong (go-ethereum CVE-2021-39137, which hit Ethereum mainnet at block 13107518 in
// versions 1.10.0 to 1.10.7). go-smilo's identity precompile returns a copy (since the
// fix of CVE-2020-26241), and this test is for it staying so.
func TestIdentityPrecompileWithOverlappingOutput(t *testing.T) {
	// memory: [0, 1, 2, 3, 4]
	code := common.FromHex("0x" +
		"6001" + "6001" + "53" + // MSTORE8(1, 1)
		"6002" + "6002" + "53" + // MSTORE8(2, 2)
		"6003" + "6003" + "53" + // MSTORE8(3, 3)
		"6004" + "6004" + "53" + // MSTORE8(4, 4)
		// CALL(gas, 4, 0, argsOffset 0, argsSize 4, retOffset 1, retSize 4): in is mem[0:4], out is mem[1:5]
		"6004" + "6001" + "6004" + "6000" + "6000" + "6004" + "5a" + "f1" + "50" +
		// RETURNDATACOPY(destOffset 0x20, offset 0, size 4), then RETURN(0x20, 4)
		"6004" + "6000" + "6020" + "3e" +
		"6004" + "6020" + "f3")
	ret, _, err := Execute(code, nil, nil, false)
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 1, 2, 3}, ret, "the data returned by the call, as the identity precompile got it")
}
