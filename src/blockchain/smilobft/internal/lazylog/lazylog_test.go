package lazylog

import (
	"bytes"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/log"
)

func TestLazyIsNotCalledWhenTheLevelIsOff(t *testing.T) {
	calls := 0
	value := Lazy{Fn: func() int { calls++; return 7 }}

	var out bytes.Buffer
	logger := log.NewLogger(log.NewTerminalHandlerWithLevel(&out, log.LevelInfo, false))
	logger.Debug("not written", "v", value)
	if calls != 0 || out.Len() != 0 {
		t.Fatalf("debug line with the level on info: %d calls, output %q", calls, out.String())
	}
	logger.Info("written", "v", value)
	if calls != 1 {
		t.Fatalf("info line: %d calls, want 1", calls)
	}
	if got := out.String(); !bytes.Contains([]byte(got), []byte("v=7")) {
		t.Fatalf("info line: %q does not show the value", got)
	}
}

func TestLazyValues(t *testing.T) {
	if got := fmt.Sprint(Lazy{Fn: func() *big.Int { return big.NewInt(5) }}); got != "5" {
		t.Errorf("big int: %q", got)
	}
	if got := fmt.Sprint(Lazy{Fn: 3}); got == "" {
		t.Error("not a function: want a message, not a panic")
	}
}
