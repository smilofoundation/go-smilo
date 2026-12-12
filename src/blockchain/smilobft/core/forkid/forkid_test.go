// Copyright 2019 The go-ethereum Authors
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

package forkid

import (
	"bytes"
	"hash/crc32"
	"math"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

//FIXME: Fix test

// The expected IDs are CRC32(genesis hash, passed fork blocks) as defined by
// EIP-2124, for the genesis blocks and forks of go-smilo.
// TestCreation tests that different genesis and fork rule combinations result in
// the correct fork ID.
func TestCreation(t *testing.T) {
	type testcase struct {
		head uint64
		want ID
	}
	tests := []struct {
		config  *params.ChainConfig
		genesis common.Hash
		cases   []testcase
	}{
		// Mainnet test cases
		{
			params.MainnetChainConfig,
			params.MainnetGenesisHash,
			[]testcase{
				{0, ID{Hash: checksumToBytes(0x318fefeb), Next: 1150000}},       // Unsynced
				{1149999, ID{Hash: checksumToBytes(0x318fefeb), Next: 1150000}}, // Last block before Homestead
				{1150000, ID{Hash: checksumToBytes(0x91dc2937), Next: 1920000}}, // First Homestead block
				{1919999, ID{Hash: checksumToBytes(0x91dc2937), Next: 1920000}}, // Last block before DAO
				{1920000, ID{Hash: checksumToBytes(0x71a71b9c), Next: 2463000}}, // First DAO block
				{2462999, ID{Hash: checksumToBytes(0x71a71b9c), Next: 2463000}}, // Last block before Tangerine
				{2463000, ID{Hash: checksumToBytes(0x99a33cc8), Next: 2675000}}, // First Tangerine block
				{2674999, ID{Hash: checksumToBytes(0x99a33cc8), Next: 2675000}}, // Last block before Spurious
				{2675000, ID{Hash: checksumToBytes(0x66433174), Next: 4370000}}, // First Spurious block
				{4369999, ID{Hash: checksumToBytes(0x66433174), Next: 4370000}}, // Last block before Byzantium
				{4370000, ID{Hash: checksumToBytes(0xf4638df7), Next: 7280000}}, // First Byzantium block
				{7279999, ID{Hash: checksumToBytes(0xf4638df7), Next: 7280000}}, // Last block before Petersburg
				{7280000, ID{Hash: checksumToBytes(0xd31f2b48), Next: 0}},       // First Petersburg block
				{8280000, ID{Hash: checksumToBytes(0xd31f2b48), Next: 0}},       // Far future
			},
		},
		// Smilo test network cases
		{
			params.TestnetChainConfig,
			params.TestnetGenesisHash,
			[]testcase{
				{0, ID{Hash: checksumToBytes(0xc9e8ce8e), Next: 310000}},      // Every fork but SixtySixPercent is active from genesis
				{309999, ID{Hash: checksumToBytes(0xc9e8ce8e), Next: 310000}}, // Last block before SixtySixPercent
				{310000, ID{Hash: checksumToBytes(0x053da3e0), Next: 0}},      // First SixtySixPercent block
				{1310000, ID{Hash: checksumToBytes(0x053da3e0), Next: 0}},     // Far future
			},
		},
		// Rinkeby test cases
		{
			params.RinkebyChainConfig,
			params.RinkebyGenesisHash,
			[]testcase{
				{0, ID{Hash: checksumToBytes(0x3b8e0691), Next: 1}},             // Unsynced
				{1, ID{Hash: checksumToBytes(0x60949295), Next: 2}},             // First Homestead block
				{2, ID{Hash: checksumToBytes(0x8bde40dd), Next: 3}},             // First Tangerine block
				{3, ID{Hash: checksumToBytes(0xcb3a64bb), Next: 1035301}},       // First Spurious block
				{1035300, ID{Hash: checksumToBytes(0xcb3a64bb), Next: 1035301}}, // Last block before Byzantium
				{1035301, ID{Hash: checksumToBytes(0x8d748b57), Next: 3660663}}, // First Byzantium block
				{3660662, ID{Hash: checksumToBytes(0x8d748b57), Next: 3660663}}, // Last block before Constantinople
				{3660663, ID{Hash: checksumToBytes(0xe49cab14), Next: 4321234}}, // First Constantinople block
				{4321233, ID{Hash: checksumToBytes(0xe49cab14), Next: 4321234}}, // Last block before Petersburg
				{4321234, ID{Hash: checksumToBytes(0xafec6b27), Next: 0}},       // First Petersburg block
				{5321234, ID{Hash: checksumToBytes(0xafec6b27), Next: 0}},       // Far future
			},
		},
		// Goerli test cases
		{
			params.GoerliChainConfig,
			params.GoerliGenesisHash,
			[]testcase{
				{0, ID{Hash: checksumToBytes(0xa3f5ab08), Next: 0}},       // Unsynced
				{2000000, ID{Hash: checksumToBytes(0xa3f5ab08), Next: 0}}, // Every fork is active from genesis
			},
		},
	}
	for i, tt := range tests {
		for j, ttt := range tt.cases {
			if have := newID(tt.config, tt.genesis, 0, ttt.head, 0); have != ttt.want {
				t.Errorf("test %d, case %d: fork ID mismatch: have %x, want %x", i, j, have, ttt.want)
			}
		}
	}
}

// TestValidation tests that a local peer correctly validates and accepts a remote
// fork ID.
func TestValidation(t *testing.T) {
	tests := []struct {
		head uint64
		id   ID
		err  error
	}{
		// Local is mainnet Petersburg, remote announces the same. No future fork is announced.
		{7987396, ID{Hash: checksumToBytes(0xd31f2b48), Next: 0}, nil},

		// Local is mainnet Petersburg, remote announces the same. Remote also announces a next fork
		// at block 0xffffffff, but that is uncertain.
		{7987396, ID{Hash: checksumToBytes(0xd31f2b48), Next: math.MaxUint64}, nil},

		// Local is mainnet currently in Byzantium only (so it's aware of Petersburg), remote announces
		// also Byzantium, but it's not yet aware of Petersburg (e.g. non updated node before the fork).
		// In this case we don't know if Petersburg passed yet or not.
		{7279999, ID{Hash: checksumToBytes(0xf4638df7), Next: 0}, nil},

		// Local is mainnet currently in Byzantium only (so it's aware of Petersburg), remote announces
		// also Byzantium, and it's also aware of Petersburg (e.g. updated node before the fork). We
		// don't know if Petersburg passed yet (will pass) or not.
		{7279999, ID{Hash: checksumToBytes(0xf4638df7), Next: 7280000}, nil},

		// Local is mainnet currently in Byzantium only (so it's aware of Petersburg), remote announces
		// also Byzantium, and it's also aware of some random fork (e.g. misconfigured Petersburg). As
		// neither forks passed at neither nodes, they may mismatch, but we still connect for now.
		{7279999, ID{Hash: checksumToBytes(0xf4638df7), Next: math.MaxUint64}, nil},

		// Local is mainnet exactly on Petersburg, remote announces Byzantium + knowledge about Petersburg. Remote
		// is simply out of sync, accept.
		{7280000, ID{Hash: checksumToBytes(0xf4638df7), Next: 7280000}, nil},

		// Local is mainnet Petersburg, remote announces Byzantium + knowledge about Petersburg. Remote
		// is simply out of sync, accept.
		{7987396, ID{Hash: checksumToBytes(0xf4638df7), Next: 7280000}, nil},

		// Local is mainnet Petersburg, remote announces Spurious + knowledge about Byzantium. Remote
		// is definitely out of sync. It may or may not need the Petersburg update, we don't know yet.
		{7987396, ID{Hash: checksumToBytes(0x66433174), Next: 4370000}, nil},

		// Local is mainnet Byzantium, remote announces Petersburg. Local is out of sync, accept.
		{7279999, ID{Hash: checksumToBytes(0xd31f2b48), Next: 0}, nil},

		// Local is mainnet Spurious, remote announces Byzantium, but is not aware of Petersburg. Local
		// out of sync. Local also knows about a future fork, but that is uncertain yet.
		{4369999, ID{Hash: checksumToBytes(0xf4638df7), Next: 0}, nil},

		// Local is mainnet Petersburg. remote announces Byzantium but is not aware of further forks.
		// Remote needs software update.
		{7987396, ID{Hash: checksumToBytes(0xf4638df7), Next: 0}, ErrRemoteStale},

		// Local is mainnet Petersburg, and isn't aware of more forks. Remote announces Petersburg +
		// 0xffffffff. Local needs software update, reject.
		{7987396, ID{Hash: checksumToBytes(0xb08efe73), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is mainnet Byzantium, and is aware of Petersburg. Remote announces Petersburg +
		// 0xffffffff. Local needs software update, reject.
		{7279999, ID{Hash: checksumToBytes(0xb08efe73), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is mainnet Petersburg, remote is Rinkeby Petersburg.
		{7987396, ID{Hash: checksumToBytes(0xafec6b27), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is mainnet Petersburg, far in the future. Remote announces Gopherium (non existing fork)
		// at some future block 88888888, for itself, but past block for local. Local is incompatible.
		//
		// This case detects non-upgraded nodes with majority hash power (typical Ropsten mess).
		{88888888, ID{Hash: checksumToBytes(0xd31f2b48), Next: 88888888}, ErrLocalIncompatibleOrStale},

		// Local is mainnet Byzantium. Remote is also in Byzantium, but announces Gopherium (non existing
		// fork) at block 7279999, before Petersburg. Local is incompatible.
		{7279999, ID{Hash: checksumToBytes(0xf4638df7), Next: 7279999}, ErrLocalIncompatibleOrStale},
	}
	for i, tt := range tests {
		filter := newFilter(params.MainnetChainConfig, params.MainnetGenesisHash, 0, func() (uint64, uint64) { return tt.head, 0 })
		if err := filter(tt.id); err != tt.err {
			t.Errorf("test %d: validation error mismatch: have %v, want %v", i, err, tt.err)
		}
	}
}

// Tests that IDs are properly RLP encoded (specifically important because we
// use uint32 to store the hash, but we need to encode it as [4]byte).
func TestEncoding(t *testing.T) {
	tests := []struct {
		id   ID
		want []byte
	}{
		{ID{Hash: checksumToBytes(0), Next: 0}, common.Hex2Bytes("c6840000000080")},
		{ID{Hash: checksumToBytes(0xdeadbeef), Next: 0xBADDCAFE}, common.Hex2Bytes("ca84deadbeef84baddcafe,")},
		{ID{Hash: checksumToBytes(math.MaxUint32), Next: math.MaxUint64}, common.Hex2Bytes("ce84ffffffff88ffffffffffffffff")},
	}
	for i, tt := range tests {
		have, err := rlp.EncodeToBytes(tt.id)
		if err != nil {
			t.Errorf("test %d: failed to encode forkid: %v", i, err)
			continue
		}
		if !bytes.Equal(have, tt.want) {
			t.Errorf("test %d: RLP mismatch: have %x, want %x", i, have, tt.want)
		}
	}
}

// timeForkConfig is a chain with block forks up to London and two time forks, Shanghai and Cancun.
func timeForkConfig() *params.ChainConfig {
	config := *params.TestChainConfig
	config.HomesteadBlock = big.NewInt(0)
	config.IstanbulBlock = big.NewInt(100)
	config.BerlinBlock = big.NewInt(200)
	config.LondonBlock = big.NewInt(300)
	shanghai, cancun := uint64(5000), uint64(9000)
	config.ShanghaiTime = &shanghai
	config.CancunTime = &cancun
	return &config
}

// The time forks (Shanghai, Cancun) come after the block forks in the fork ID: the checksum covers their
// timestamps, and the next fork is a timestamp once the last block fork has passed.
func TestCreationWithTimeForks(t *testing.T) {
	var (
		config  = timeForkConfig()
		genesis = common.HexToHash("0x0102030405060708")
	)
	// the checksums by hand, as EIP-2124 and EIP-6122 define them
	sum := crc32.ChecksumIEEE(genesis[:])
	var sums []uint32
	for _, fork := range []uint64{100, 200, 300, 5000, 9000} {
		sum = checksumUpdate(sum, fork)
		sums = append(sums, sum)
	}
	start := crc32.ChecksumIEEE(genesis[:])

	tests := []struct {
		head, time uint64
		want       ID
	}{
		{0, 0, ID{Hash: checksumToBytes(start), Next: 100}},
		{99, 99999, ID{Hash: checksumToBytes(start), Next: 100}}, // the time does not count before the block forks pass
		{100, 0, ID{Hash: checksumToBytes(sums[0]), Next: 200}},
		{299, 0, ID{Hash: checksumToBytes(sums[1]), Next: 300}},
		{300, 0, ID{Hash: checksumToBytes(sums[2]), Next: 5000}},
		{300, 4999, ID{Hash: checksumToBytes(sums[2]), Next: 5000}},
		{1000, 5000, ID{Hash: checksumToBytes(sums[3]), Next: 9000}},
		{1000, 8999, ID{Hash: checksumToBytes(sums[3]), Next: 9000}},
		{1000, 9000, ID{Hash: checksumToBytes(sums[4]), Next: 0}},
		{1000, 99999, ID{Hash: checksumToBytes(sums[4]), Next: 0}},
	}
	for i, tt := range tests {
		if have := newID(config, genesis, 0, tt.head, tt.time); have != tt.want {
			t.Errorf("test %d (head %d, time %d): fork ID mismatch: have %x, want %x", i, tt.head, tt.time, have, tt.want)
		}
	}
	// a time fork which is not scheduled leaves the ID alone, a chain without time forks has the ID it always had
	without := *config
	without.ShanghaiTime, without.CancunTime = nil, nil
	if have := newID(&without, genesis, 0, 1000, 99999); have != (ID{Hash: checksumToBytes(sums[2]), Next: 0}) {
		t.Errorf("a chain without time forks: have %x", have)
	}
	// Cancun alone (the Shanghai fork is not scheduled)
	onlyCancun := *config
	onlyCancun.ShanghaiTime = nil
	sumCancun := checksumUpdate(sums[2], 9000)
	if have := newID(&onlyCancun, genesis, 0, 1000, 8999); have != (ID{Hash: checksumToBytes(sums[2]), Next: 9000}) {
		t.Errorf("Cancun alone, before: have %x", have)
	}
	if have := newID(&onlyCancun, genesis, 0, 1000, 9000); have != (ID{Hash: checksumToBytes(sumCancun), Next: 0}) {
		t.Errorf("Cancun alone, after: have %x", have)
	}
	// a time fork at or before the genesis is part of its ruleset, as the block fork at block 0 is
	atGenesis := *config
	atGenesis.ShanghaiTime = new(uint64)
	if have := newID(&atGenesis, genesis, 0, 1000, 8999); have != (ID{Hash: checksumToBytes(sums[2]), Next: 9000}) {
		t.Errorf("Shanghai at the genesis: have %x", have)
	}
}

// A node validates the fork ID of a peer across a time fork, as it does across a block fork.
func TestValidationWithTimeForks(t *testing.T) {
	var (
		config  = timeForkConfig()
		genesis = common.HexToHash("0x0102030405060708")
	)
	sum := crc32.ChecksumIEEE(genesis[:])
	var sums []uint32
	for _, fork := range []uint64{100, 200, 300, 5000, 9000} {
		sum = checksumUpdate(sum, fork)
		sums = append(sums, sum)
	}
	tests := []struct {
		head, time uint64
		id         ID
		err        error
	}{
		// local and remote are before Shanghai, and agree on it
		{1000, 4000, ID{Hash: checksumToBytes(sums[2]), Next: 5000}, nil},
		// local is after Cancun, the remote is after Shanghai and knows Cancun: it is syncing
		{1000, 9500, ID{Hash: checksumToBytes(sums[3]), Next: 9000}, nil},
		// local is after Shanghai, the remote is after Cancun: the local node is out of sync
		{1000, 6000, ID{Hash: checksumToBytes(sums[4]), Next: 0}, nil},
		// local is after Shanghai and before Cancun, the remote is also, and does not know Cancun: it has not passed
		{1000, 6000, ID{Hash: checksumToBytes(sums[3]), Next: 0}, nil},
		// local is after Cancun, the remote is after Shanghai and does not know Cancun: it needs an update
		{1000, 9500, ID{Hash: checksumToBytes(sums[3]), Next: 0}, ErrRemoteStale},
		// the remote announces a fork at a time which passed for the local node: the chains are incompatible
		{1000, 6000, ID{Hash: checksumToBytes(sums[3]), Next: 5500}, ErrLocalIncompatibleOrStale},
		// a remote chain with other forks
		{1000, 6000, ID{Hash: checksumToBytes(0xdeadbeef), Next: 0}, ErrLocalIncompatibleOrStale},
	}
	for i, tt := range tests {
		filter := newFilter(config, genesis, 0, func() (uint64, uint64) { return tt.head, tt.time })
		if err := filter(tt.id); err != tt.err {
			t.Errorf("test %d: validation error mismatch: have %v, want %v", i, err, tt.err)
		}
	}
}

// The Prague fork is a time fork, after the Cancun one: it is in the fork id from its time on, and a chain
// without it has the id it had.
func TestCreationWithPragueFork(t *testing.T) {
	var (
		config  = timeForkConfig()
		genesis = common.HexToHash("0x0102030405060708")
	)
	before := newID(config, genesis, 0, 1000, 99999)
	withPrague := *config
	prague := uint64(20000)
	withPrague.PragueTime = &prague
	withPrague.DepositContractAddress = common.Address{0xde, 0x90}
	withPrague.BlobScheduleConfig = params.DefaultBlobSchedule
	// until its time the chain has the id of the chain without it, and announces the fork
	have := newID(&withPrague, genesis, 0, 1000, 9000)
	if have.Hash != before.Hash || have.Next != 20000 {
		t.Errorf("before the Prague fork: have %x, want the hash %x and the next fork 20000", have, before.Hash)
	}
	// from its time on the id has the fork in its checksum
	want := checksumToBytes(checksumUpdate(binaryChecksum(before.Hash), 20000))
	if have := newID(&withPrague, genesis, 0, 1000, 20000); have != (ID{Hash: want, Next: 0}) {
		t.Errorf("at the Prague fork: have %x, want %x", have, ID{Hash: want})
	}
	if before.Next != 0 {
		t.Errorf("the chain without the fork has a next fork: %x", before)
	}
}

func binaryChecksum(b [4]byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// The forks of the section of proof of work are in the id: Etchash, and every rule of Ethereum Classic which is a block, each on its
// own (the real ones share blocks), but not the sizes (the era length, the length of the pause).
func TestForkIDHasTheForksOfThePoWSection(t *testing.T) {
	cfg := &params.ChainConfig{ChainID: big.NewInt(1), HomesteadBlock: big.NewInt(1000), PoW: &params.PoWConfig{
		ECIP1099Block: big.NewInt(11),
		Classic: &params.ClassicConfig{
			EIP160Block: big.NewInt(1), ECIP1010PauseBlock: big.NewInt(2), ECIP1010Length: big.NewInt(77777), ECIP1017Block: big.NewInt(3),
			ECIP1017EraRounds: big.NewInt(88888), ECIP1041Block: big.NewInt(4), EIP3529Block: big.NewInt(5), EIP3541Block: big.NewInt(6),
			EIP3651Block: big.NewInt(7), EIP3855Block: big.NewInt(8), EIP3860Block: big.NewInt(9),
		}}}
	forks, _ := gatherForks(cfg, 0)
	want := []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 1000, 77779}
	if len(forks) != len(want) {
		t.Fatalf("forks %v, want %v", forks, want)
	}
	for i := range want {
		if forks[i] != want[i] {
			t.Fatalf("forks %v, want %v", forks, want)
		}
	}
}
