package rawdb

import (
	"io/ioutil"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Closing the database has to stop the freeze loop, which otherwise keeps the
// closed database in memory.
func TestDatabaseCloseStopsFreezer(t *testing.T) {
	dir, err := ioutil.TempDir("", "freezer")
	require.NoError(t, err)
	defer os.RemoveAll(dir)

	open := func() {
		db, err := NewDatabaseWithFreezer(NewMemoryDatabase(), dir, "", false)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	open() // the first database starts goroutines which live as long as the process
	before := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		open()
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	require.True(t, runtime.NumGoroutine() <= before, "goroutines grew from %d to %d", before, runtime.NumGoroutine())
}
