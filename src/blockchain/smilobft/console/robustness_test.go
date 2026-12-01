package console

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func evaluator(t *testing.T) (func(string) string, func()) {
	tester := newTester(t, nil)
	return func(code string) string {
		tester.output.Reset()
		tester.console.Evaluate(code)
		return strings.TrimSpace(tester.output.String())
	}, func() { tester.Close(t) }
}

// With "geth console" the node runs in the console's process, so nothing typed
// may panic. A panic here ends the test binary.
func TestNoArgumentPanics(t *testing.T) {
	evaluate, done := evaluator(t)
	defer done()

	values := []string{"null", "undefined", "1", "-1", "1.5", "NaN", `""`, `"a"`, "true", "{}", "[]", "[null]", "function(){}", "new Date()", "Symbol('x')"}
	args := []string{""}
	for _, a := range values {
		args = append(args, a, `"a",`+a+`,`+a, `"a","b",`+a, a+","+a+","+a)
		for _, b := range values {
			args = append(args, a+","+b)
		}
	}
	for _, function := range []string{
		"personal.newAccount", "personal.openWallet", "personal.unlockAccount", "personal.sign",
		"admin.sleep", "admin.sleepBlocks", "jeth.send", "jeth.sendAsync", "console.log", "console.error",
		"setTimeout", "clearTimeout", "require", "load", "clearHistory", "inspect",
	} {
		for _, a := range args {
			// a number is a time to sleep
			if strings.HasPrefix(function, "admin.sleep") && strings.HasPrefix(a, "1") {
				continue
			}
			evaluate(fmt.Sprintf("%s(%s)", function, a))
		}
	}
	// values for the printer, and things thrown
	for _, value := range []string{
		"({get a(){throw 1}})", "Object.create(null)", "var o={}; o.o=o; o", "Symbol('x')", "(function(a){})",
		"new Date(NaN)", "new BigNumber(-1)", "[undefined,null]", "Math", "this", "new Uint8Array(3)",
		"new ArrayBuffer(3)", "/re/", "new Error('e')", "({toString: null})", "({constructor: null})",
		"({constructor: {name: 1}})", "new String('s')", "new Number(1)", "new Boolean(true)", "[,1]",
		"({length: -1})", "web3", "eth", "personal", "admin", "debug", "jeth",
		"throw null", "throw undefined", "throw 1", "throw {}",
		"setTimeout(function(){ throw 1 }, 1)", "setTimeout(1, 1)", "clearTimeout(null)",
	} {
		evaluate(value)
	}
	time.Sleep(200 * time.Millisecond) // timers run after their command
	assert.Equal(t, "5", evaluate("2 + 3"), "the console no longer answers")
}

func TestPrintsObjectWithoutPrototype(t *testing.T) {
	evaluate, done := evaluator(t)
	defer done()

	assert.Equal(t, "{}", evaluate("Object.create(null)"))
	assert.NotContains(t, evaluate("var o = Object.create(null); o.a = 1; o"), "unprintable")
	assert.Contains(t, evaluate("o"), "a: 1")
}

// setTimeout passes on the arguments after the delay.
func TestTimerArguments(t *testing.T) {
	evaluate, done := evaluator(t)
	defer done()

	evaluate(`var got = "nothing"; setTimeout(function() { got = Array.prototype.slice.call(arguments).join() }, 1, "x", "y")`)
	assert.Eventually(t, func() bool { return evaluate("got") == `"x,y"` }, 5*time.Second, 20*time.Millisecond, evaluate("got"))
}
