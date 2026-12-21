// Copyright 2019 The go-smilo Authors
// Copyright 2016 The go-ethereum Authors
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

package private

import (
	"errors"
	"os"

	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/private/privatetransactionmanager"
)

// UnreachableError says that the vault could not be asked for a payload, see
// privatetransactionmanager.UnreachableError.
type UnreachableError = privatetransactionmanager.UnreachableError

// MaxPayloadSize is the most bytes of the payload of a private transaction, see
// privatetransactionmanager.MaxPayloadSize.
const MaxPayloadSize = privatetransactionmanager.MaxPayloadSize

// ErrPayloadTooLarge is the refusal to send a payload above MaxPayloadSize.
var ErrPayloadTooLarge = privatetransactionmanager.ErrPayloadTooLarge

// Unreachable says that the error is one of the vault of this node: it is no
// fault of the block or of who sent it.
func Unreachable(err error) bool {
	var unreachable *UnreachableError
	return errors.As(err, &unreachable)
}

type BlackboxVault interface {
	Post(data []byte, from string, to []string) ([]byte, error)
	StoreRaw(data []byte, from string) ([]byte, error)
	PostRawTransaction(data []byte, to []string) ([]byte, error)
	Get(data []byte) ([]byte, error)
}

func GetBlackboxVault(targetIPC string) BlackboxVault {
	log.Debug("################ GetBlackboxVault, ", "targetIPC", targetIPC)
	config := os.Getenv(targetIPC)
	if config != "" {
		return privatetransactionmanager.CreateNew(config)
	} else {
		log.Error("################ ERROR: GetBlackboxVault, targetIPC is blank ???, ", "targetIPC", targetIPC)
	}
	return nil
}

var VaultInstance = GetBlackboxVault("PRIVATE_CONFIG")
