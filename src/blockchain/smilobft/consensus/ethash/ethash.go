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

// Package ethash is what is left of the proof of work engine: the rules of the header, the difficulty, the rewards and the
// fakers which the tests and the chains driven through the Engine API use. There is no proof of work in it: the algorithm,
// the cache and the dataset, the sealer and the memory maps were removed (go-ethereum did the same in 1.12.0), and no node
// of go-smilo ever ran them (the engine of a node with a PowMode of zero was the full faker, see eth/engine_select.go).
package ethash

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// Mode defines the type and amount of verification an ethash engine makes.
type Mode uint

const (
	ModeNormal Mode = iota // the proof of work: it is gone, the mode is kept as the number which old configs hold
	ModeTest
	ModeFake
	ModeFullFake
)

// Config is what the configuration of the engine had. The fields stay so that the config files which have them still load
// (go-smilo refuses a config file with a key which it does not know); nothing reads them but PowMode.
type Config struct {
	CacheDir         string
	CachesInMem      int
	CachesOnDisk     int
	CachesLockMmap   bool
	DatasetDir       string
	DatasetsInMem    int
	DatasetsOnDisk   int
	DatasetsLockMmap bool
	PowMode          Mode

	Log log.Logger `toml:"-"`
}

// ErrNoProofOfWork is returned for what needs real proof of work: sealing a block.
var ErrNoProofOfWork = errors.New("proof of work is not supported: the ethash engine only checks the rules of the header")

// Ethash is a consensus engine which checks the rules of the Ethereum headers before the merge and does not check or make
// proof of work.
type Ethash struct {
	config Config

	// The fields below are hooks for testing
	fakeFail  uint64        // Block number which fails the seal check even in fake mode
	fakeDelay time.Duration // Time delay to sleep for before returning from verify
}

// NewFaker creates a ethash consensus engine with a fake PoW scheme that accepts
// all blocks' seal as valid, though they still have to conform to the Ethereum
// consensus rules.
func NewFaker() *Ethash {
	return &Ethash{config: Config{PowMode: ModeFake, Log: log.Root()}}
}

// NewFakeFailer creates a ethash consensus engine with a fake PoW scheme that
// accepts all blocks as valid apart from the single one specified, though they
// still have to conform to the Ethereum consensus rules.
func NewFakeFailer(fail uint64) *Ethash {
	return &Ethash{config: Config{PowMode: ModeFake, Log: log.Root()}, fakeFail: fail}
}

// NewFakeDelayer creates a ethash consensus engine with a fake PoW scheme that
// accepts all blocks as valid, but delays verifications by some time, though
// they still have to conform to the Ethereum consensus rules.
func NewFakeDelayer(delay time.Duration) *Ethash {
	return &Ethash{config: Config{PowMode: ModeFake, Log: log.Root()}, fakeDelay: delay}
}

// NewFullFaker creates an ethash consensus engine with a full fake scheme that
// accepts all blocks as valid, without checking any consensus rules whatsoever.
func NewFullFaker() *Ethash {
	return &Ethash{config: Config{PowMode: ModeFullFake, Log: log.Root()}}
}

// Close implements consensus.Engine: there is nothing to stop.
func (ethash *Ethash) Close() error { return nil }

// Threads, SetThreads and Hashrate keep the engine a consensus.PoW for the code of the miner which asks: there is no
// mining, no threads and no hashrate.
func (ethash *Ethash) Threads() int           { return 0 }
func (ethash *Ethash) SetThreads(threads int) {}
func (ethash *Ethash) Hashrate() float64      { return 0 }

// Seal implements consensus.Engine: there is no proof of work to make.
func (ethash *Ethash) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	return nil, ErrNoProofOfWork
}

// APIs implements consensus.Engine: the engine has none (eth_getWork, eth_submitWork and eth_submitHashrate went with
// the sealer).
func (ethash *Ethash) APIs(chain consensus.ChainHeaderReader) []rpc.API { return nil }

// Protocol implements consensus.Engine.Protocol
func (ethash *Ethash) ProtocolOld() consensus.Protocol {
	return consensus.EthProtocol
}
