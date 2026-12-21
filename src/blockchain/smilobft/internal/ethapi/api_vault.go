// Copyright 2019 The go-smilo Authors
// Copyright 2015 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package ethapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/private"
)

// Quorum
//
// Additional arguments in order to support transaction privacy
type PrivateTxArgs struct {
	PrivateFor []string `json:"privateFor"`
}

// signsAsPrivate reports whether the signature is one of a private transaction, or one without a chain ID,
// which is over the same hash: SubmitTransaction marks that one as private. A signature for a chain ID would
// give another sender once marked, and a typed transaction can not be marked.
func signsAsPrivate(tx *types.Transaction) bool {
	v, _, _ := tx.RawSignatureValues()
	if tx.Type() != types.LegacyTxType || !v.IsUint64() {
		return false
	}
	u := v.Uint64()
	return u == 27 || u == 28 || tx.IsPrivate()
}

// SendRawTransactionVault will add the signed transaction to the Vault and to the transaction pool.
// The sender is responsible for signing the transaction and using the correct nonce.
func (s *TransactionAPI) SendRawPrivateTransaction(ctx context.Context, encodedTx hexutil.Bytes, args PrivateTxArgs) (common.Hash, error) {
	if private.VaultInstance == nil {
		return common.Hash{}, fmt.Errorf("vault is not enabled")
	}

	tx := new(types.Transaction)
	if err := rlp.DecodeBytes(encodedTx, tx); err != nil {
		return common.Hash{}, err
	}

	data := tx.Data()
	IsPrivate := args.PrivateFor != nil

	if IsPrivate {
		// before the payload goes to the recipients: a transaction which is not signed as a private one
		// would be executed as a public one
		if !s.b.ChainConfig().IsSmilo {
			return common.Hash{}, errNoPrivateTransactions
		}
		if !signsAsPrivate(tx) {
			return common.Hash{}, fmt.Errorf("sign a legacy transaction as a private one (v 37 or 38) or without a chain ID (v 27 or 28)")
		}
		if tx.GasPrice().Sign() != 0 || tx.Value().Sign() != 0 {
			return common.Hash{}, fmt.Errorf("a private transaction has gas price 0 and value 0")
		}
		if len(data) > 0 {
			log.Info("sending vault tx", "data", fmt.Sprintf("%x", data), "privatefor", args.PrivateFor)
			key, err := private.VaultInstance.PostRawTransaction(data, args.PrivateFor)
			if err != nil {
				return common.Hash{}, err
			}
			log.Info("sent vault tx", "key", fmt.Sprintf("%x", key), "privatefor", args.PrivateFor)
			// the recipients got the payload under the key which the vault answers: it has to be the one the transaction
			// holds, or no party can read what it runs
			if !bytes.Equal(key, data) {
				return common.Hash{}, fmt.Errorf("the vault sent the payload under the key %x, the transaction holds %x", key, data)
			}
		}
	} else {
		return common.Hash{}, fmt.Errorf("transaction is not vault type")
	}

	return SubmitTransaction(ctx, s.b, tx, IsPrivate)
}

// Get the Vault Transaction content
func (s *BlockChainAPI) GetVaultTransaction(digestHex string) (data string, err error) {
	if private.VaultInstance == nil {
		err = fmt.Errorf("vault is not enabled")
		return data, err
	}

	if len(digestHex) < 3 {
		err = fmt.Errorf("invalid digest hex")
		return data, err
	}
	if digestHex[:2] == "0x" {
		digestHex = digestHex[2:]
	}
	var b []byte
	b, err = hex.DecodeString(digestHex)
	if err != nil {
		return data, err
	}
	if len(b) != 64 {
		err = fmt.Errorf("expected a digest of length 64, but got %d", len(b))
		return data, err
	}
	var responseData []byte
	responseData, err = private.VaultInstance.Get(b)
	if err != nil {
		return data, err
	}
	data = fmt.Sprintf("0x%x", responseData)
	return data, nil
}
