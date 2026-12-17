package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The evidence of the engine is the operation 0x05 of stage A: a stage B chain has the operation 0x15 and not the other, and a stage A
// chain sends what the engine found, unchanged.
func TestEvidenceDataByStage(t *testing.T) {
	data := []byte{vm.StakingOpEvidence, 0xc1, 0x02, 0x03}
	a := &params.ZBFTConfig{SeatSize: big.NewInt(1), TermLength: 100}
	out, value, gas, err := evidenceTx(a, data)
	require.NoError(t, err)
	require.Equal(t, data, out, "stage A: unchanged")
	require.Zero(t, value.Sign())
	require.Equal(t, uint64(1_000_000), gas)
	out, _, _, err = evidenceTx(nil, data)
	require.NoError(t, err)
	require.Equal(t, data, out, "no ZBFT config: unchanged")
	b := &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}
	got, value, gas, err := evidenceTx(b, data)
	require.NoError(t, err)
	require.Equal(t, []byte{vm.StageBOpReport, 0xc1, 0x02, 0x03}, got, "stage B: the operation 0x15 with the same RLP")
	require.Zero(t, value.Sign())
	require.Equal(t, uint64(1_000_000), gas)
	require.Equal(t, byte(vm.StakingOpEvidence), data[0], "the input is not changed")
	// what has no body is not touched
	out, _, _, err = evidenceTx(b, []byte{vm.StakingOpEvidence})
	require.NoError(t, err)
	require.Equal(t, []byte{vm.StakingOpEvidence}, out)
	_, _, _, err = evidenceTx(b, []byte{vm.StakingOpFault, 1, 2})
	require.Error(t, err, "a report which does not decode is not sent")
}

// A proof of the rules is the operation 0x06 on a stage A chain and the operation 0x16 on a stage B chain; an accusation carries the bond
// there, and the gas is the one of a proof of its size on both.
func TestEvidenceTxOfAProofOfTheRules(t *testing.T) {
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := common.Address{0x42}
	c := &types.Committee{Members: []types.CommitteeMember{{Address: seal, VotingPower: big.NewInt(1), ConsensusKeyBytes: bk.PublicKey().Marshal()}}}
	require.NoError(t, c.Enrich())
	prop := message.NewPropose(1, 5, 0, types.NewBlockWithHeader(&types.Header{Number: big.NewInt(5)}),
		func(h common.Hash) blst.Signature { return bk.Sign(h[:]) }, &c.Members[0]).ToLight()
	data := func(kind rules.EventType) []byte {
		raw, err := rules.EncodeProof(&rules.Proof{Type: kind, Rule: rules.PO, Message: prop})
		require.NoError(t, err)
		rep, err := staking.EncodeFaultReport(&staking.FaultReport{Seals: []common.Address{seal}, Proof: raw})
		require.NoError(t, err)
		return append([]byte{vm.StakingOpFault}, rep...)
	}
	a := &params.ZBFTConfig{SeatSize: big.NewInt(1), TermLength: 100}
	b := &params.ZBFTConfig{StageB: &params.ZBFTStageB{ReportBond: big.NewInt(77)}}

	acc := data(rules.Accusation)
	rep, _ := staking.DecodeFaultReport(acc[1:])
	wantGas := params.TxGas + params.TxDataNonZeroGasEIP2028*uint64(len(acc)) + staking.FaultGas(rep) + 100_000
	out, value, gas, err := evidenceTx(a, acc)
	require.NoError(t, err)
	require.Equal(t, acc, out, "stage A: the operation 0x06")
	require.Zero(t, value.Sign())
	require.Equal(t, wantGas, gas)

	out, value, gas, err = evidenceTx(b, acc)
	require.NoError(t, err)
	require.Equal(t, byte(vm.StageBOpFault), out[0], "stage B: the operation 0x16, the same RLP")
	require.Equal(t, acc[1:], out[1:])
	require.Equal(t, int64(77), value.Int64(), "an accusation carries the bond")
	require.Equal(t, wantGas, gas, "the gas of the proof, not the 1,000,000 of an evidence")
	require.Equal(t, byte(vm.StakingOpFault), acc[0], "the input is not changed")

	// a proof of misbehaviour and an innocence proof carry no coin
	for _, kind := range []rules.EventType{rules.Misbehaviour, rules.Innocence} {
		out, value, _, err = evidenceTx(b, data(kind))
		require.NoError(t, err)
		require.Equal(t, byte(vm.StageBOpFault), out[0])
		require.Zero(t, value.Sign(), "kind %d", kind)
	}
}
