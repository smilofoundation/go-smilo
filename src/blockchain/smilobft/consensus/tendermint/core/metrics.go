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
	"github.com/ethereum/go-ethereum/metrics"
)

var (
	HeightChangeMeter = metrics.NewRegisteredMeter("tendermint/height/change", nil)
	RoundChangeMeter  = metrics.NewRegisteredMeter("tendermint/round/change", nil)
	ProposeTimer      = metrics.NewRegisteredTimer("tendermint/timer/propose", nil)
	PrevoteTimer      = metrics.NewRegisteredTimer("tendermint/timer/prevote", nil)
	PrecommitTimer    = metrics.NewRegisteredTimer("tendermint/timer/precommit", nil)

	// metrics to measure duration of tendermint phases
	HeightTimer            = metrics.NewRegisteredTimer("tendermint/height", nil)             // duration of a height
	RoundTimer             = metrics.NewRegisteredTimer("tendermint/round", nil)              // duration of a round
	ProposeStepTimer       = metrics.NewRegisteredTimer("tendermint/step/propose", nil)       // duration of propose phase
	PrevoteStepTimer       = metrics.NewRegisteredTimer("tendermint/step/prevote", nil)       // duration of prevote phase
	PrecommitStepTimer     = metrics.NewRegisteredTimer("tendermint/step/precommit", nil)     // duration of precommit phase
	PrecommitDoneStepTimer = metrics.NewRegisteredTimer("tendermint/step/precommitDone", nil) // duration of precommit done phase

	ProposalSentTimer     = metrics.NewRegisteredTimer("tendermint/proposal/sent", nil)     // time between round start and proposal sent
	ProposalReceivedTimer = metrics.NewRegisteredTimer("tendermint/proposal/received", nil) // time between round start and proposal received
	ProposalVerifiedTimer = metrics.NewRegisteredTimer("tendermint/proposal/verified", nil) // time to verify proposal
	CommitTimer           = metrics.NewRegisteredTimer("tendermint/commit", nil)            // time between round start and commit (--> block queued for insertion)

	// Instant metrics

	ProposeBg   = bufferedGauge{}
	PrevoteBg   = bufferedGauge{}
	PrecommitBg = bufferedGauge{}

	// metrics to measure duration of tendermint phases
	HeightBg            = bufferedGauge{} // duration of a height
	RoundBg             = bufferedGauge{} // duration of a round
	ProposeStepBg       = bufferedGauge{} // duration of propose phase
	PrevoteStepBg       = bufferedGauge{} // duration of prevote phase
	PrecommitStepBg     = bufferedGauge{} // duration of precommit phase
	PrecommitDoneStepBg = bufferedGauge{} // duration of precommit done phase

	ProposalSentBlockTSDeltaBg     = bufferedGauge{} // time between block timestamp and proposal sent
	ProposalReceivedBlockTSDeltaBg = bufferedGauge{} // time between block timestamp and proposal received
	ProposalVerifiedBg             = bufferedGauge{} // time to verify proposal

	PrevoteSentBlockTSDeltaBg   = bufferedGauge{} // time between block timestamp and prevote sent
	PrevoteQuorumBlockTSDeltaBg = bufferedGauge{} // time between block timestamp and prevote quorum received

	PrecommitSentBlockTSDeltaBg   = bufferedGauge{} // time between block timestamp and precommit sent
	PrecommitQuorumBlockTSDeltaBg = bufferedGauge{} // time between block timestamp and precommit quorum received

	CommitBg              = bufferedGauge{} // time between round start and commit (--> block queued for insertion)
	CandidateBlockDelayBg = bufferedGauge{} // time between candidate block submission and handling in core

	MsgProposalBg  = bufferedGauge{} // time to handle proposal
	MsgPrevoteBg   = bufferedGauge{} // time to handle prevote
	MsgPrecommitBg = bufferedGauge{} // time to handle precommit

	MsgProposalPackets  = metrics.NewRegisteredMeter("core/handler/msg/proposal/packets", nil)  //nolint:goconst
	MsgPrevotePackets   = metrics.NewRegisteredMeter("core/handler/msg/prevote/packets", nil)   //nolint:goconst
	MsgPrecommitPackets = metrics.NewRegisteredMeter("core/handler/msg/precommit/packets", nil) //nolint:goconst

	AggregatorCoreTransitBg = bufferedGauge{} // measures time for message passing from backend to aggregator

	// temporary metrics to evaluate whether core.roundChangeMu is causing lock contention issues
	RoundChangeMuBg = bufferedGauge{}

	// temporary metrics to identify the cause of spikes in message processing time (Autonity 0.14.1; the gauges are no-ops)
	BackendPostBg     = bufferedGauge{}
	FutureRoundLockBg = bufferedGauge{}
	GossipBg          = bufferedGauge{}
)

// bufferedGauge is the instant metric of Autonity (metrics.BufferedGauge): go-smilo's metrics package, the one of
// go-ethereum, does not have it. The engine records the values as upstream does; nothing is kept.
type bufferedGauge struct{}

// Add records a value (nothing here).
func (bufferedGauge) Add(int64) {}
