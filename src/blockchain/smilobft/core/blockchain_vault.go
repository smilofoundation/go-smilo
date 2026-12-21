// Copyright 2026 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/private"
)

// vaultPoll is how often a waiting import asks the vault again, and vaultWarn
// how often it says that it waits.
var (
	vaultPoll = time.Second
	vaultWarn = 10 * time.Second
)

// ErrInsertionInterrupted is what an import ends with which is interrupted while
// it waits for the vault: the blocks are not refused.
var ErrInsertionInterrupted = errInsertionInterrupted

// EndVaultWait ends the imports which wait for the vault, now and from now on.
func (bc *BlockChain) EndVaultWait() {
	bc.stopWaiting.Do(func() { close(bc.waitStopped) })
}

// waitingForVault runs an import again for as long as it fails because the
// vault cannot be asked for the payload of a private transaction. The wait is
// outside the import, so no lock of the chain is held: the node goes on
// answering. It ends with errInsertionInterrupted when the chain stops
// (StopInsert) or insertions are interrupted (InterruptInsert, with which a sync
// which is cancelled waits for its import).
func (bc *BlockChain) waitingForVault(insert func() error) error {
	for {
		err := insert()
		var unreachable *private.UnreachableError
		if !errors.As(err, &unreachable) {
			return err
		}
		if !bc.awaitPayload(unreachable) {
			return errInsertionInterrupted
		}
	}
}

// awaitPayload returns true when the vault can be asked for the payload again,
// and false when the import has to end.
func (bc *BlockChain) awaitPayload(unreachable *private.UnreachableError) bool {
	var warned time.Time
	for {
		if time.Since(warned) >= vaultWarn {
			log.Warn("The block has a private transaction and the vault cannot be reached: waiting for it",
				"payload", fmt.Sprintf("%x", unreachable.Hash), "err", unreachable.Err)
			warned = time.Now()
		}
		select {
		case <-bc.waitStopped:
			return false
		case <-time.After(vaultPoll):
		}
		if bc.insertStopped() {
			return false
		}
		_, err := private.VaultInstance.Get(unreachable.Hash)
		if !private.Unreachable(err) {
			log.Info("The vault can be reached again", "payload", fmt.Sprintf("%x", unreachable.Hash))
			return !bc.insertStopped()
		}
		errors.As(err, &unreachable)
	}
}
