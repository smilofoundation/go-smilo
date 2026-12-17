// Copyright 2014 The go-ethereum Authors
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

package txpool

import "errors"

var (
	// ErrAlreadyKnown is returned if the transactions is already contained
	// within the pool.
	ErrAlreadyKnown = errors.New("already known")

	// ErrInvalidSender is returned if the transaction contains an invalid signature.
	ErrInvalidSender = errors.New("invalid sender")

	// ErrUnderpriced is returned if a transaction's gas price is too low to be
	// included in the pool. If the gas price is lower than the minimum configured
	// one for the transaction pool, use ErrTxGasPriceTooLow instead.
	ErrUnderpriced = errors.New("transaction underpriced")

	// ErrReplaceUnderpriced is returned if a transaction is attempted to be replaced
	// with a different one without the required price bump.
	ErrReplaceUnderpriced = errors.New("replacement transaction underpriced")

	// ErrTxGasPriceTooLow is returned if a transaction's gas price is below the
	// minimum configured for the transaction pool.
	ErrTxGasPriceTooLow = errors.New("transaction gas price below minimum")

	// ErrAccountLimitExceeded is returned if a transaction would exceed the number
	// allowed by a pool for a single account.
	ErrAccountLimitExceeded = errors.New("account limit exceeded")

	// ErrGasLimit is returned if a transaction's requested gas limit exceeds the
	// maximum allowance of the current block.
	ErrGasLimit = errors.New("exceeds block gas limit")

	// ErrNegativeValue is a sanity error to ensure no one is able to specify a
	// transaction with a negative value.
	ErrNegativeValue = errors.New("negative value")

	// ErrOversizedData is returned if the input data of a transaction is greater
	// than some meaningful limit a user might use. This is not a consensus error
	// making the transaction invalid, rather a DOS protection.
	ErrOversizedData = errors.New("oversized data")

	// ErrTxBlobLimitExceeded is returned if a transaction would exceed the number
	// of blobs allowed by blobpool.
	ErrTxBlobLimitExceeded = errors.New("transaction blob limit exceeded")

	// ErrOverdraft is returned if a transaction would cause the senders balance to go negative
	// thus invalidating a potential large number of transactions.
	ErrOverdraft = errors.New("transaction would cause overdraft")

	// ErrInsufficientMinFunds is returned if the total cost of executing a transaction
	// is higher than the min balance that the user's account should have. (0.01)
	ErrInsufficientMinFunds = errors.New("insufficient funds, minimum required is 0.01")

	// ErrEtherValueUnsupported is returned if a transaction specifies an Ether Value
	// for a private Quorum transaction.
	ErrEtherValueUnsupported = errors.New("ether value is not supported for private transactions")

	// ErrAlreadyReserved is returned if the sender address has a pending transaction
	// in a different subpool. For example, this error is returned in response to any
	// input transaction of non-blob type when a blob transaction from this sender
	// remains pending (and vice-versa).
	ErrAlreadyReserved = errors.New("address already reserved")

	// ErrInflightTxLimitReached is returned when the maximum number of in-flight
	// transactions is reached for specific accounts.
	ErrInflightTxLimitReached = errors.New("in-flight transaction limit reached for delegated accounts")

	// ErrKZGVerificationError is returned when a KZG proof was not verified correctly.
	ErrKZGVerificationError = errors.New("KZG verification error")

	// The errors of the anonymous operations of a stage B chain (docs/zbft-stage-b.md, the carrier). ErrAnonMalformed is a transaction which
	// is wrong whatever the state is (coin, gas below the cost of the operation, a calldata which does not decode): a peer which relays one
	// is dropped. The others depend on the state, so no peer is blamed for them.
	ErrAnonMalformed = errors.New("malformed anonymous operation")
	// ErrAnonProof is an anonymous operation whose proof the pool checked against the head and which failed: the check cost a pairing and
	// gave nothing. One such is no fault (the head can have moved under an honest peer); many from one peer are (the score of the peer,
	// eth/fetcher). A refusal which comes from the state (a spent nullifier, a root out of the ring) is not one.
	ErrAnonProof = errors.New("the proof of the anonymous operation does not verify")
	// ErrAnonWasted is an anonymous operation which the pool refused after it had paid for its proof (a valid one, or one the cache knew): the
	// pool refuses what it can before the proof, so what is left (a registration key seen before, a closed window, a lane the head cannot
	// see) is a cost the sender could repeat for nothing with a new proof each time. It is a strike, like ErrAnonProof.
	ErrAnonWasted      = errors.New("the anonymous operation was refused after its proof was checked")
	ErrBlobToStaking   = errors.New("a blob transaction to the reserved account of a stage B chain")
	ErrAnonGapped      = errors.New("an anonymous operation must be executable now (no nonce gap)")
	ErrAnonPoolFull    = errors.New("the pool holds as many anonymous operations of this lane as it keeps, and this one pays no more than the cheapest")
	ErrAnonUnderpriced = errors.New("an anonymous operation with this nullifier is pooled and this one does not pay the price bump")
)
