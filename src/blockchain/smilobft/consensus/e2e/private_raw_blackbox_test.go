//go:build linux
// +build linux

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The code of a creation which deploys the two bytes 0x602a.
var rawPayload = hexutil.MustDecode("0x6002600c60003960026000f3602a")

// storeRawOnTheVault is what a client library does first (smilo.js, the bound contracts): it gives the payload to the vault
// of its node, on the public port, and gets the key of the payload, which it signs in the transaction in the place of the
// payload.
func storeRawOnTheVault(t *testing.T, n *node, payload []byte) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]string{"payload": base64.StdEncoding.EncodeToString(payload), "from": n.publicKey})
	require.NoError(t, err)
	var key []byte
	eventually(t, 30*time.Second, "storeraw on the vault", func() error {
		res, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/storeraw", n.bbPort), "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		defer res.Body.Close()
		answer, _ := ioutil.ReadAll(res.Body)
		if res.StatusCode != 200 {
			return fmt.Errorf("storeraw answered %d: %s", res.StatusCode, answer)
		}
		var decoded struct{ Key string }
		if err := json.Unmarshal(answer, &decoded); err != nil {
			return err
		}
		key, err = base64.StdEncoding.DecodeString(decoded.Key)
		return err
	})
	require.Len(t, key, 64)
	return key
}

// vaultReads asks the vault of a node, on its socket, for the payload of a key: what the node does when a block has the
// transaction. The answer is empty for a vault which has no payload under the key.
func vaultReads(t *testing.T, n *node, key []byte) (int, []byte) {
	t.Helper()
	socket := filepath.Join(n.dir, "bb.ipc")
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}, Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", "http://vault/receiveraw", nil)
	require.NoError(t, err)
	req.Header.Set("c11n-key", base64.StdEncoding.EncodeToString(key))
	res, err := client.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	body, err := ioutil.ReadAll(res.Body)
	require.NoError(t, err)
	if res.StatusCode != 200 {
		return res.StatusCode, nil
	}
	payload, err := base64.StdEncoding.DecodeString(string(body))
	require.NoError(t, err, "the answer of the vault is base64")
	return res.StatusCode, payload
}

// signPrivate signs a transaction as a client does and gives its RLP.
func signPrivate(t *testing.T, n *node, tx *types.Transaction, signer types.Signer) hexutil.Bytes {
	t.Helper()
	signed, err := types.SignTx(tx, signer, n.key)
	require.NoError(t, err)
	encoded, err := rlp.EncodeToBytes(signed)
	require.NoError(t, err)
	return encoded
}

func pendingNonce(t *testing.T, n *node) uint64 {
	t.Helper()
	var nonce hexutil.Uint64
	require.NoError(t, n.client.Call(&nonce, "eth_getTransactionCount", n.address, "pending"))
	return uint64(nonce)
}

// checkRawPrivate says which nodes ran the creation: the parties have the code of the payload, the others have not.
func checkRawPrivate(t *testing.T, nodes []*node, hash common.Hash, parties int) common.Address {
	t.Helper()
	waitReceipts(t, nodes, hash)
	var receipt txReceipt
	require.NoError(t, nodes[0].client.Call(&receipt, "eth_getTransactionReceipt", hash))
	require.NotNil(t, receipt.ContractAddress)
	for i, n := range nodes {
		var code hexutil.Bytes
		require.NoError(t, n.client.Call(&code, "eth_getCode", receipt.ContractAddress, "latest"))
		if i < parties {
			require.Equal(t, "0x602a", code.String(), "code on node %d, a party", i)
		} else {
			require.Equal(t, "0x", code.String(), "code on node %d, not a party", i)
		}
		var tx struct {
			Input hexutil.Bytes `json:"input"`
		}
		require.NoError(t, n.client.Call(&tx, "eth_getTransactionByHash", hash))
		require.Len(t, tx.Input, 64, "node %d has the key of the payload in the transaction", i)
	}
	return *receipt.ContractAddress
}

// The raw private transaction of a client (#299): the payload is stored on the vault of the sender before the recipients are
// known, the transaction which is signed holds the key which the vault answered, and eth_sendRawPrivateTransaction makes the
// vault give the payload to the recipients under that same key. The parties run it, a node which is no party does not. Before,
// the node asked the vault to send the payload with a body the vault could not read, and the vault made the payload again under
// another key.
func TestRawPrivateTransactionsOfAClient(t *testing.T) {
	nw := newNetwork(t)
	nw.startValidators(writeGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,tendermint,admin")
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	// the vaults need to know each other's keys first, which takes a few seconds after they start
	var hash common.Hash
	var key []byte
	eventually(t, 60*time.Second, "a raw private transaction to node 1", func() error {
		key = storeRawOnTheVault(t, nodes[0], rawPayload)
		tx := types.NewContractCreation(pendingNonce(t, nodes[0]), new(big.Int), 0x30d40, new(big.Int), key)
		return nodes[0].client.Call(&hash, "eth_sendRawPrivateTransaction",
			signPrivate(t, nodes[0], tx, types.HomesteadSigner{}), map[string]interface{}{"privateFor": []string{nodes[1].publicKey}})
	})
	contract := checkRawPrivate(t, nodes, hash, 2)

	// the vault of the sender and the one of the recipient hold the payload under the key of the transaction; the vault of a
	// node which is no party holds none
	for i, n := range nodes {
		status, payload := vaultReads(t, n, key)
		if i < 2 {
			require.Equal(t, 200, status, "vault %d", i)
			require.Equal(t, rawPayload, payload, "vault %d", i)
		} else {
			require.NotEqual(t, 200, status, "vault %d holds a payload which was not sent to it", i)
		}
	}
	t.Logf("the contract %s was made by a raw private transaction under the key %x", contract.Hex(), key[:8])

	// the same, with the transaction which the node fills in (eth_fillTransaction with privateFor stores the payload through
	// the socket of the vault, not the public port)
	// the flow of the documentation: the transaction which the node fills in is signed by the node (eth_signTransaction, the
	// account is unlocked) and sent
	var filled struct {
		Raw hexutil.Bytes          `json:"raw"`
		Tx  map[string]interface{} `json:"tx"`
	}
	require.NoError(t, nodes[1].client.Call(&filled, "eth_fillTransaction", map[string]interface{}{
		"from": nodes[1].address, "data": hexutil.Bytes(rawPayload), "gas": "0x30d40",
		"privateFor": []string{nodes[2].publicKey},
	}))
	var unsigned types.Transaction
	require.NoError(t, unsigned.UnmarshalBinary(filled.Raw))
	require.Len(t, unsigned.Data(), 64, "the filled transaction has the key, not the payload")
	// the tx says chainId 1 (the V of 37 of a private transaction); the node signs it as it was filled
	filled.Tx["from"] = nodes[1].address
	filled.Tx["privateFor"] = []string{nodes[2].publicKey}
	var signed struct {
		Raw hexutil.Bytes `json:"raw"`
	}
	require.NoError(t, nodes[1].client.Call(&signed, "eth_signTransaction", filled.Tx))
	var second common.Hash
	require.NoError(t, nodes[1].client.Call(&second, "eth_sendRawPrivateTransaction", signed.Raw, map[string]interface{}{"privateFor": []string{nodes[2].publicKey}}))
	waitReceipts(t, nodes, second)
	var receipt txReceipt
	require.NoError(t, nodes[1].client.Call(&receipt, "eth_getTransactionReceipt", second))
	require.NotNil(t, receipt.ContractAddress)
	for i, want := range []string{"0x", "0x602a", "0x602a", "0x"} {
		var code hexutil.Bytes
		require.NoError(t, nodes[i].client.Call(&code, "eth_getCode", receipt.ContractAddress, "latest"))
		require.Equal(t, want, code.String(), "code of the filled transaction on node %d (parties: 1 and 2)", i)
	}

	checkSameBlocks(t, nodes)
}

// A vault older than v2.0.2 makes the payload again under another key and sends that: no recipient could read the transaction.
// The node asks the release and refuses before anything is sent, so the transaction is not in the pool either.
func TestRawPrivateTransactionNeedsANewVault(t *testing.T) {
	nw := newNetworkWithVault(t, validators, "blackbox-v2-0")
	nw.startValidators(writeGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,tendermint,admin")
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	key := storeRawOnTheVault(t, nodes[0], rawPayload)
	tx := types.NewContractCreation(pendingNonce(t, nodes[0]), new(big.Int), 0x30d40, new(big.Int), key)
	var hash common.Hash
	err := nodes[0].client.Call(&hash, "eth_sendRawPrivateTransaction",
		signPrivate(t, nodes[0], tx, types.HomesteadSigner{}), map[string]interface{}{"privateFor": []string{nodes[1].publicKey}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "v2.0.2")
	require.Equal(t, uint64(0), pendingNonce(t, nodes[0]), "the transaction is not in the pool")

	// the vault of the recipient has no payload under the key: nothing was sent
	status, _ := vaultReads(t, nodes[1], key)
	require.NotEqual(t, 200, status)
}
