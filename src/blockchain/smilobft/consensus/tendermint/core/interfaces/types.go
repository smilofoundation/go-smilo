package interfaces

import (
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/ping"
)

type Services struct {
	Broadcaster func(c Core) Broadcaster
	Prevoter    func(c Core) Prevoter
	Proposer    func(c Core) Proposer
	Precommiter func(c Core) Precommiter
	Gossiper    func(b Backend) Gossiper
	Selector    func(r Router) interfaces.PeerSelector
	Pinger      func(r Router) ping.Pinger
}
