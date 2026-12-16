package eth

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The evidence of the engine is the operation 0x05 of stage A: a stage B chain has the operation 0x15 and not the other, and a stage A
// chain sends what the engine found, unchanged.
func TestEvidenceDataByStage(t *testing.T) {
	data := []byte{vm.StakingOpEvidence, 0xc1, 0x02, 0x03}
	a := &params.ZBFTConfig{SeatSize: big.NewInt(1), TermLength: 100}
	require.Equal(t, data, evidenceData(a, data), "stage A: unchanged")
	require.Equal(t, data, evidenceData(nil, data), "no ZBFT config: unchanged")
	b := &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}
	got := evidenceData(b, data)
	require.Equal(t, []byte{vm.StageBOpReport, 0xc1, 0x02, 0x03}, got, "stage B: the operation 0x15 with the same RLP")
	require.Equal(t, byte(vm.StakingOpEvidence), data[0], "the input is not changed")
	// what is not the evidence of an equivocation (a proof of the rules, 0x06) or has no body is not touched
	fault := []byte{vm.StakingOpFault, 1, 2}
	require.Equal(t, fault, evidenceData(b, fault))
	require.Equal(t, []byte{vm.StakingOpEvidence}, evidenceData(b, []byte{vm.StakingOpEvidence}))
}
