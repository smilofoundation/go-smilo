package privatetransactionmanager

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A node does not read more than a payload of MaxPayloadSize bytes from its vault, and does not send more (#294): the
// gas limit of a private transaction pays for what a party runs, and the transaction has only the hash.

func payloadOf(size int) []byte { return bytes.Repeat([]byte{0xab}, size) }

func TestAPayloadOfTheLargestSizeIsRead(t *testing.T) {
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) { payload(w, string(payloadOf(MaxPayloadSize))) })

	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Equal(t, payloadOf(MaxPayloadSize), got)
}

// A payload which is larger is not read: it is an answer of no payload, and it is not asked again.
func TestAPayloadAboveTheLargestSizeIsNoPayload(t *testing.T) {
	slowAfter(t, time.Hour) // a loaded machine is not the case under test
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) { payload(w, string(payloadOf(MaxPayloadSize+1))) })

	for i := 0; i < 3; i++ {
		got, err := vault.Get([]byte("hash"))
		require.NoError(t, err, "it is an answer, not an unreachable vault")
		assert.Empty(t, got)
	}
	assert.Equal(t, 1, f.count("hash"), "the answer is kept, so the payload is not read for each transaction")
	// and the vault is not taken for gone
	f.set(func(_ string, w http.ResponseWriter) { payload(w, "secret") })
	got, err := vault.Get([]byte("other"))
	require.NoError(t, err)
	assert.Equal(t, "secret", string(got))
}

// What the vault sends is read only up to the limit, and the connection is closed: a body of any size is not read to its end,
// the client of net/http would do that when it closes a body.
func TestAHugeAnswerIsNotReadWhole(t *testing.T) {
	f, vault := newFake(t)
	var written atomic.Int64
	done := make(chan struct{})
	f.set(func(_ string, w http.ResponseWriter) {
		defer close(done)
		chunk := []byte(strings.Repeat("QUJD", 64*1024)) // 256 KiB of base64
		for i := 0; i < 1600; i++ {                      // 400 MiB
			n, err := w.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	})
	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Empty(t, got)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the vault is still sending: the node did not close the connection")
	}
	assert.Less(t, written.Load(), int64(8*1024*1024), "what the vault wrote before it saw the connection closed")
}

// A vault whose answer has line ends in the base64, as some encoders do, still gives a payload of the largest size.
func TestTheLargestPayloadWithLineEndsIsRead(t *testing.T) {
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) {
		encoded := base64.StdEncoding.EncodeToString(payloadOf(MaxPayloadSize))
		w.Write([]byte(encoded))
		w.Write([]byte("\n"))
	})
	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Equal(t, payloadOf(MaxPayloadSize), got)
}

// A payload which is too large is not sent, and the vault is not asked.
func TestAPayloadAboveTheLargestSizeIsNotSent(t *testing.T) {
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) { payload(w, "ok") })
	big := payloadOf(MaxPayloadSize + 1)

	_, err := vault.Post(big, "from", []string{"to"})
	assert.True(t, errors.Is(err, ErrPayloadTooLarge), "%v", err)
	_, err = vault.StoreRaw(big, "from")
	assert.True(t, errors.Is(err, ErrPayloadTooLarge), "%v", err)
	_, err = vault.PostRawTransaction(big, []string{"to"})
	assert.True(t, errors.Is(err, ErrPayloadTooLarge), "%v", err)
	assert.Equal(t, 0, f.count(""), "the vault was not asked")
}

// Each request of the node has a connection of its own, and the connection is closed with the answer: a node which asks its
// vault for the payload of every private transaction of a block does not keep a file for each of them until the next garbage
// collection.
func TestEveryRequestClosesItsConnection(t *testing.T) {
	open := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Skip("no /proc/self/fd on this system")
		}
		return len(entries)
	}
	f, vault := newFake(t)
	f.set(notFound)
	slowAfter(t, time.Hour)
	before := open()
	for i := 0; i < 300; i++ {
		_, err := vault.Get([]byte(fmt.Sprintf("hash-%d", i)))
		require.NoError(t, err)
	}
	assert.Less(t, open()-before, 10, "files which 300 requests left open")
}
