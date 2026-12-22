package privatetransactionmanager

import (
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The key of a raw transaction goes to the vault as base64 text, as the vault reads every body: raw bytes made it answer
// "not a valid key", and no transaction was ever sent.
func TestARawSendPostsTheKeyAsBase64(t *testing.T) {
	f, vault := newFake(t)
	key := make([]byte, 64)
	for i := range key {
		key[i] = byte(0xc0 + i%32) // not text, not a valid base64 string as it is
	}
	got, err := vault.PostRawTransaction(key, []string{"to1", "to2"})
	require.NoError(t, err)
	assert.Equal(t, key, got, "the vault answers the key which it keeps the payload under")

	require.Len(t, f.signedTo, 1)
	body, err := base64.StdEncoding.DecodeString(f.signedTo[0][0])
	require.NoError(t, err, "the body is base64")
	assert.Equal(t, key, body)
	assert.Equal(t, "to1,to2", f.signedTo[0][1])
}

// A vault which answers another key has sent the payload to nobody who can find it by the key of the transaction: the node
// reads the answer, and the caller of eth_sendRawPrivateTransaction compares it.
func TestARawSendReturnsWhatTheVaultAnswers(t *testing.T) {
	f, vault := newFake(t)
	f.signed = func(_ []byte, _ string, w http.ResponseWriter) { payload(w, "another key") }
	got, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
	require.NoError(t, err)
	assert.Equal(t, "another key", string(got))
}

func TestARawSendFailsWhenTheVaultRefuses(t *testing.T) {
	f, vault := newFake(t)
	f.signed = func(_ []byte, _ string, w http.ResponseWriter) { w.WriteHeader(http.StatusExpectationFailed) }
	_, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
	assert.Error(t, err)
	assert.False(t, unreachable(err))
}

// A vault older than the release which keeps the key of a raw transaction makes the payload again and sends it under another
// key: nothing is sent to it.
func TestARawSendNeedsAVaultWhichKeepsTheKey(t *testing.T) {
	for _, old := range []string{"v2.0.1", "v2.0.0", "v1.9.9", "", "garbage", "v2.0"} {
		f, vault := newFake(t)
		f.version = old
		if old == "" {
			f.version = " " // not a release
		}
		_, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
		require.Error(t, err, "release %q", old)
		assert.Contains(t, err.Error(), MinRawVaultVersion, "release %q", old)
		assert.Empty(t, f.signedTo, "release %q: the old vault was not asked to send", old)
	}
}

// The release is asked for every send: a vault which is replaced by an older one while the node runs is not trusted for what it was.
func TestTheReleaseOfTheVaultIsAskedForEverySend(t *testing.T) {
	f, vault := newFake(t)
	for i := 0; i < 3; i++ {
		_, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
		require.NoError(t, err)
	}
	assert.Equal(t, 3, f.versions)

	f.mu.Lock()
	f.version = "v2.0.1" // downgraded while the node runs
	f.mu.Unlock()
	_, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
	require.Error(t, err)
	assert.Len(t, f.signedTo, 3, "the downgraded vault was not asked to send")

	f.mu.Lock()
	f.version = "v2.1.0"
	f.mu.Unlock()
	_, err = vault.PostRawTransaction([]byte("the key"), []string{"to"})
	require.NoError(t, err)
	assert.Equal(t, 5, f.versions)
}

// A vault which does not tell its release is refused, and the failure is not kept.
func TestAVaultWhichDoesNotTellItsReleaseIsRefused(t *testing.T) {
	f, vault := newFake(t)
	f.versionStatus = http.StatusInternalServerError
	_, err := vault.PostRawTransaction([]byte("the key"), []string{"to"})
	require.Error(t, err)
	assert.Empty(t, f.signedTo)
	f.mu.Lock()
	f.versionStatus = 0
	f.mu.Unlock()
	_, err = vault.PostRawTransaction([]byte("the key"), []string{"to"})
	require.NoError(t, err)
}

func TestVersionAtLeast(t *testing.T) {
	for have, want := range map[string]bool{
		"v2.0.2": true, "v2.0.3": true, "v2.1.0": true, "v3.0.0": true, "2.0.2": true, " v2.0.2\n": true, "v10.0.0": true,
		"v2.0.1": false, "v1.99.99": false, "v2.0": false, "v2.0.2.1": false, "": false, "vx.y.z": false, "v2.0.-1": false, "v2.0.3-rc1": false, "v+2.0.2": false, "v2.0.2-5-gabc": false, "v02.0.2": false,
	} {
		assert.Equal(t, want, versionAtLeast(have, "v2.0.2"), "%q", have)
	}
}
