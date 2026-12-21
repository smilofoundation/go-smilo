package privatetransactionmanager

import (
	"encoding/base64"
	"errors"
	"io/ioutil"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeVault answers /receiveraw on a unix socket as its test says, hash by hash.
type fakeVault struct {
	mu     sync.Mutex
	asked  map[string]int
	answer func(hash string, w http.ResponseWriter)

	// what a vault of Smilo-blackbox does for a raw transaction (/version, /sendsignedtx)
	version       string                                              // the release it says, "v2.0.2" when empty
	signed        func(body []byte, to string, w http.ResponseWriter) // /sendsignedtx; it answers the body as it is when nil
	versionStatus int                                                 // the status of /version, 200 when 0
	versions      int                                                 // how often /version was asked
	signedTo      [][3]string                                         // body, c11n-to, Content-Type of every /sendsignedtx
}

func (f *fakeVault) count(hash string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked[hash]
}

func (f *fakeVault) set(answer func(hash string, w http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

// serve starts the fake vault on the socket.
func (f *fakeVault) serve(t *testing.T, socket string) {
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/upcheck" {
			return
		}
		if r.URL.Path == "/version" {
			f.mu.Lock()
			f.versions++
			version, status := f.version, f.versionStatus
			f.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			if version == "" {
				version = "v2.0.2"
			}
			w.Write([]byte(version))
			return
		}
		if r.URL.Path == "/sendsignedtx" {
			body, _ := ioutil.ReadAll(r.Body)
			f.mu.Lock()
			f.signedTo = append(f.signedTo, [3]string{string(body), r.Header.Get("c11n-to"), r.Header.Get("Content-Type")})
			signed := f.signed
			f.mu.Unlock()
			if signed == nil {
				w.Write(body)
				return
			}
			signed(body, r.Header.Get("c11n-to"), w)
			return
		}
		key, _ := base64.StdEncoding.DecodeString(r.Header.Get("c11n-key"))
		f.mu.Lock()
		f.asked[string(key)]++
		answer := f.answer
		f.mu.Unlock()
		answer(string(key), w)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
}

func payload(w http.ResponseWriter, data string) {
	w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(data))))
}

func notFound(_ string, w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }

// shortTimeout makes a vault which does not answer a matter of milliseconds.
func shortTimeout(t *testing.T) {
	saved := requestTimeout
	requestTimeout = 300 * time.Millisecond
	t.Cleanup(func() { requestTimeout = saved })
}

func newFake(t *testing.T) (*fakeVault, *BlackboxVault) {
	shortTimeout(t)
	socket := filepath.Join(t.TempDir(), "v.ipc")
	f := &fakeVault{asked: map[string]int{}, answer: notFound}
	f.serve(t, socket)
	return f, CreateNew(socket)
}

func unreachable(err error) bool {
	var u *UnreachableError
	return errors.As(err, &u)
}

func TestAPayloadIsAskedOnce(t *testing.T) {
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) { payload(w, "secret") })

	for i := 0; i < 3; i++ {
		got, err := vault.Get([]byte("hash"))
		require.NoError(t, err)
		assert.Equal(t, "secret", string(got))
	}
	assert.Equal(t, 1, f.count("hash"))
}

// An answer which is no payload is not kept: the payload can come later.
func TestNoPayloadIsNotCached(t *testing.T) {
	slowAfter(t, time.Hour) // a loaded machine is not the case under test
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusBadRequest} {
		f, vault := newFake(t)
		f.set(func(_ string, w http.ResponseWriter) { w.WriteHeader(status) })

		got, err := vault.Get([]byte("hash"))
		require.NoError(t, err, "status %d is an answer", status)
		assert.Empty(t, got)

		f.set(func(_ string, w http.ResponseWriter) { payload(w, "secret") })
		got, err = vault.Get([]byte("hash"))
		require.NoError(t, err)
		assert.Equal(t, "secret", string(got), "after a %d", status)
	}
}

// slowAfter sets from when on an answer of "no payload" counts as slow.
func slowAfter(t *testing.T, d time.Duration) {
	saved := slowAnswer
	slowAnswer = d
	t.Cleanup(func() { slowAnswer = saved })
}

// A sender can make a payload which the vault takes long to refuse and name it
// in many transactions: it is asked once.
func TestASlowNoPayloadIsAskedOnce(t *testing.T) {
	slowAfter(t, 50*time.Millisecond)
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) {
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	})
	for i := 0; i < 5; i++ {
		got, err := vault.Get([]byte("hash"))
		require.NoError(t, err)
		assert.Empty(t, got)
	}
	assert.Equal(t, 1, f.count("hash"))
}

// A vault which was not running at the start is used as soon as it runs, and
// until then it has not said that the node is no party.
func TestAVaultWhichStartsAfterTheNode(t *testing.T) {
	shortTimeout(t)
	socket := filepath.Join(t.TempDir(), "v.ipc")
	vault := CreateNew(socket)
	require.NotNil(t, vault)

	_, err := vault.Get([]byte("hash"))
	require.True(t, unreachable(err), "have %v", err)
	var u *UnreachableError
	require.True(t, errors.As(err, &u))
	assert.Equal(t, "hash", string(u.Hash))
	_, err = vault.Post([]byte("data"), "", nil)
	assert.Error(t, err)

	f := &fakeVault{asked: map[string]int{}, answer: func(_ string, w http.ResponseWriter) { payload(w, "secret") }}
	f.serve(t, socket)
	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Equal(t, "secret", string(got))
}

func TestAVaultWhichStops(t *testing.T) {
	shortTimeout(t)
	socket := filepath.Join(t.TempDir(), "v.ipc")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/upcheck" {
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go server.Serve(listener)
	vault := CreateNew(socket)
	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Empty(t, got)

	require.NoError(t, server.Close())
	_, err = vault.Get([]byte("hash"))
	require.True(t, unreachable(err), "have %v", err)
}

// A vault which takes requests and answers none of them is not reachable.
func TestAVaultWhichHangs(t *testing.T) {
	f, vault := newFake(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.set(func(string, http.ResponseWriter) { <-release })

	_, err := vault.Get([]byte("hash"))
	require.True(t, unreachable(err), "have %v", err)

	f.set(func(_ string, w http.ResponseWriter) { payload(w, "secret") })
	got, err := vault.Get([]byte("hash"))
	require.NoError(t, err)
	assert.Equal(t, "secret", string(got), "the failure was not kept")
}

// A failure which belongs to one hash must not stop the node: whoever sends a
// transaction can make such a payload.
func TestAVaultWhichFailsForOneHash(t *testing.T) {
	for name, fail := range map[string]func(release chan struct{}, w http.ResponseWriter){
		"no answer": func(release chan struct{}, _ http.ResponseWriter) { <-release },
		"broken body": func(_ chan struct{}, w http.ResponseWriter) {
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("c2Vj"))
		},
		"closed connection": func(chan struct{}, http.ResponseWriter) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			f, vault := newFake(t)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			f.set(func(hash string, w http.ResponseWriter) {
				if hash == "poison" {
					fail(release, w)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			})
			for i := 0; i < 3; i++ {
				got, err := vault.Get([]byte("poison"))
				require.NoError(t, err)
				assert.Empty(t, got)
			}
			// the transport of go may send a request again by itself after a broken connection
			assert.LessOrEqual(t, f.count("poison"), 2, "asked twice, then kept")
			assert.GreaterOrEqual(t, f.count("poison"), 2)
		})
	}
}

// A body which is cut off is not a payload, and not the answer "no payload".
func TestABrokenBodyOfEveryAnswer(t *testing.T) {
	f, vault := newFake(t)
	f.set(func(_ string, w http.ResponseWriter) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("c2Vj"))
	})
	_, err := vault.Get([]byte("hash"))
	require.True(t, unreachable(err), "have %v", err)
}

func TestCallsAtTheSameTime(t *testing.T) {
	shortTimeout(t)
	socket := filepath.Join(t.TempDir(), "v.ipc")
	vault := CreateNew(socket)
	f := &fakeVault{asked: map[string]int{}, answer: func(_ string, w http.ResponseWriter) { payload(w, "secret") }}
	f.serve(t, socket)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := vault.Get([]byte{byte(i % 4), 1})
			assert.NoError(t, err)
			assert.Equal(t, "secret", string(got))
		}()
	}
	wg.Wait()
}

func TestNoVault(t *testing.T) {
	_, err := CreateNew("ignore").Get([]byte("hash"))
	assert.True(t, errors.Is(err, ErrBlackboxIsNotStarted), "have %v", err)
	assert.False(t, unreachable(err))
}
