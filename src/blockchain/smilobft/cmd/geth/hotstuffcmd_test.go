package main

import (
	"encoding/json"
	"math/big"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestHotStuffBLSKeyEntry(t *testing.T) {
	nodeKey, blsKey, err := autcrypto.GenAutonityKeys()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "keys")
	if err := autcrypto.SaveAutonityKeys(file, nodeKey, blsKey); err != nil {
		t.Fatal(err)
	}
	out, err := hotstuffBLSKeyEntry(file, big.NewInt(2017))
	if err != nil {
		t.Fatal(err)
	}
	var entry map[common.Address]params.BLSKey
	if err := json.Unmarshal(out, &entry); err != nil {
		t.Fatal(err)
	}
	address := crypto.PubkeyToAddress(nodeKey.PublicKey)
	k, ok := entry[address]
	if !ok || len(entry) != 1 {
		t.Fatalf("%s", out)
	}
	if _, err := blscert.CheckKey(big.NewInt(2017), address, k.Key, k.Proof); err != nil {
		t.Fatal(err)
	}
	if _, err := hotstuffBLSKeyEntry(filepath.Join(t.TempDir(), "none"), big.NewInt(1)); err == nil {
		t.Fatal("a missing file")
	}
}
