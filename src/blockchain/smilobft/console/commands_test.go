package console

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A mistake in a command has to be answered, not panic: with "geth console" the
// node runs in the console's process.
func TestMistakenCommands(t *testing.T) {
	tester := newTester(t, nil)
	defer tester.Close(t)

	for _, command := range []string{
		"personal.unlockAccount()",
		"personal.unlockAccount(null)",
		"personal.unlockAccount(undefined)",
		"personal.sign()",
		"personal.sign(null, null)",
		"personal.openWallet()",
		"personal.openWallet(null)",
		"personal.newAccount(1)",
		"personal.newAccount(null)",
		"personal.newAccount(undefined)",
		"admin.sleep()",
		"admin.sleep(null)",
		"admin.sleepBlocks()",
		"admin.sleepBlocks(1, null, 3)",
	} {
		tester.output.Reset()
		assert.NotPanics(t, func() { tester.console.Evaluate(command) }, command)
		assert.Contains(t, tester.output.String(), "Error", command)
	}
}

// personal.sign and admin.sleepBlocks, used correctly.
func TestSignAndSleepBlocks(t *testing.T) {
	tester := newTester(t, nil)
	defer tester.Close(t)

	evaluate := func(command string) string {
		tester.output.Reset()
		tester.console.Evaluate(command)
		return strings.TrimSpace(tester.output.String())
	}
	account := evaluate(`personal.newAccount("password")`)
	// the account manager hears of a new account after newAccount returns
	for deadline := time.Now().Add(10 * time.Second); evaluate(`eth.accounts.length`) != "1"; time.Sleep(10 * time.Millisecond) {
		require.True(t, time.Now().Before(deadline), "account %s not listed", account)
	}
	signature := evaluate(`personal.sign("0x01", eth.accounts[0], "password")`)
	assert.Len(t, signature, 134, "account %s: %s", account, signature) // "0x" and 65 bytes, quoted
	assert.Contains(t, evaluate(`admin.sleepBlocks(0, 1)`), "true")
	assert.Contains(t, evaluate(`admin.sleep(0)`), "true")
}
