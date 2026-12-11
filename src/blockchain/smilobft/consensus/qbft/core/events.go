// Copyright 2017 The go-ethereum Authors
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

package core

import (
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

type backlogEvent struct {
	src istanbul.Validator
	msg *message
}

// timeoutEvent says that the timer of a round expired. It names the height and the round of the timer: a timer which
// fired just before the validator moved on posts its event after the move, and the event must not end the new round.
type timeoutEvent struct {
	sequence uint64
	round    uint64
}
