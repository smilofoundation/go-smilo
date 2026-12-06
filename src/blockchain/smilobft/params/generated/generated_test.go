package generated

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
)

// The genesis of go-smilo keeps the ABI of a contract as JSON text (the config of a chain is
// stored with the chain and must not change with a release): the text must give the ABI which
// the node uses for the same contract.
func TestAbiJSONGivesTheAbi(t *testing.T) {
	for name, contract := range map[string]struct {
		text string
		abi  abi.ABI
		code []byte
	}{
		"Autonity":            {AutonityAbiJSON, AutonityAbi, AutonityBytecode},
		"AutonityUpgradeTest": {AutonityUpgradeTestAbiJSON, AutonityUpgradeTestAbi, AutonityUpgradeTestBytecode},
		"Accountability":      {AccountabilityAbiJSON, AccountabilityAbi, AccountabilityBytecode},
		"Oracle":              {OracleAbiJSON, OracleAbi, OracleBytecode},
		"ACU":                 {ACUAbiJSON, ACUAbi, ACUBytecode},
		"Stabilization":       {StabilizationAbiJSON, StabilizationAbi, StabilizationBytecode},
		"SupplyControl":       {SupplyControlAbiJSON, SupplyControlAbi, SupplyControlBytecode},
		"AutonityTest":        {AutonityTestAbiJSON, AutonityTestAbi, AutonityTestBytecode},
		"AccountabilityTest":  {AccountabilityTestAbiJSON, AccountabilityTestAbi, AccountabilityTestBytecode},
		"UpgradeManager":      {UpgradeManagerAbiJSON, UpgradeManagerAbi, UpgradeManagerBytecode},
	} {
		parsed, err := abi.JSON(strings.NewReader(contract.text))
		require.NoError(t, err, name)
		require.NotEmpty(t, parsed.Methods, name)
		require.Equal(t, len(contract.abi.Methods), len(parsed.Methods), name)
		require.Equal(t, len(contract.abi.Events), len(parsed.Events), name)
		require.NotEmpty(t, contract.code, name+" has no bytecode")
	}
}

// The RPC gives the ABI of the Autonity contract as JSON (tendermint_getContractABI): it has to read back.
func TestAbiMarshalsAndReadsBack(t *testing.T) {
	data, err := json.Marshal(&AutonityAbi)
	require.NoError(t, err)
	var back abi.ABI
	require.NoError(t, json.Unmarshal(data, &back))
	require.Equal(t, len(AutonityAbi.Methods), len(back.Methods))
	require.Equal(t, len(AutonityAbi.Events), len(back.Events))
}
