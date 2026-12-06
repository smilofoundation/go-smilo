package protocol

import (
	"errors"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/p2p"
)

const (
	errACNHandler = iota
)

const acnErrorSuspensionSpan = 60 // num of blocks, peer is not allowed to set up connection

var errorToString = map[int]string{
	errACNHandler: "acn message handling error",
}

func newACNError(backend Backend, err error) *p2p.ProtocolError {
	desc, ok := errorToString[errACNHandler]
	if !ok {
		panic("invalid error code")
	}
	pError := &p2p.ProtocolError{Suspension: func() uint64 {
		var suspension = uint64(acnErrorSuspensionSpan)
		if errors.Is(err, message.ErrBadSignature) {
			// TODO: implement more harsh exponential approach disconnection?
			suspension = epochPeriod(backend)
		}
		//Note: Can add more errors here for different suspension span
		return suspension
	}, Code: errACNHandler, Message: desc}
	pError.Message += ": " + err.Error()
	return pError
}

// epochPeriod reads the epoch period from the Autonity contract: a peer which sent a message with a bad signature is
// suspended for an epoch. (Upstream reads it from a cache of the contract's parameters, which go-smilo does not have.)
func epochPeriod(backend Backend) uint64 {
	chain := backend.Chain()
	state, _, err := chain.State()
	if err != nil {
		return acnErrorSuspensionSpan
	}
	period, err := chain.ProtocolContracts().EpochPeriod(chain.CurrentHeader(), state)
	if err != nil || period == nil {
		return acnErrorSuspensionSpan
	}
	return period.Uint64()
}
