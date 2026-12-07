package ethapi

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts"
)

// A node can run with an external signer, or without accounts, and then it has no
// keystore. The calls which need one must say so: they went for the first
// keystore of the manager and crashed the node before go-ethereum 1.9.16.
func TestKeystoreCallsWithoutKeystore(t *testing.T) {
	am := accounts.NewManager(&accounts.Config{})
	api := &PersonalAccountAPI{am: am, b: &noKeystoreBackend{am: am}}

	_, err := api.NewAccount("password")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keystore")

	_, err = api.ImportRawKey("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291", "password")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keystore")

	unlocked := uint64(10)
	_, err = api.UnlockAccount(context.Background(), common.HexToAddress("0xaa"), "password", &unlocked)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keystore")

	assert.False(t, api.LockAccount(common.HexToAddress("0xaa")))
}

// noKeystoreBackend answers what UnlockAccount asks of the backend.
type noKeystoreBackend struct {
	Backend
	am *accounts.Manager
}

func (b *noKeystoreBackend) ExtRPCEnabled() bool               { return false }
func (b *noKeystoreBackend) AccountManager() *accounts.Manager { return b.am }
