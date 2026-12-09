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

package params

import (
	"math"
	"math/big"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Quorum - test code size and transaction size limit in chain config
func TestMaxCodeSizeAndTransactionSizeLimit(t *testing.T) {
	type testData struct {
		size  uint64
		valid bool
		err   string
	}
	type testDataType struct {
		isCodeSize bool
		data       []testData
	}

	const codeSizeErr = "Genesis max code size must be between 24 and 128"
	const txSizeErr = "Genesis transaction size limit must be between 32 and 128"
	var codeSizeData = []testData{
		{23, false, codeSizeErr},
		{24, true, ""},
		{50, true, ""},
		{128, true, ""},
		{129, false, codeSizeErr},
	}

	var txSizeData = []testData{
		{31, false, txSizeErr},
		{32, true, ""},
		{50, true, ""},
		{128, true, ""},
		{129, false, txSizeErr},
	}

	var testDataArr = []testDataType{
		{true, codeSizeData},
		{false, txSizeData},
	}

	for _, td := range testDataArr {
		var ccfg *ChainConfig
		for _, d := range td.data {
			var msgPrefix string
			if td.isCodeSize {
				ccfg = &ChainConfig{MaxCodeSize: d.size, CustomTransactionSizeLimit: 50}
				msgPrefix = "max code size"
			} else {
				ccfg = &ChainConfig{MaxCodeSize: 50, CustomTransactionSizeLimit: d.size}
				msgPrefix = "transaction size limit"
			}
			err := ccfg.IsValid()
			if d.valid {
				if err != nil {
					t.Errorf(msgPrefix+" %d, expected no error but got %v", d.size, err)
				}
			} else {
				if err == nil {
					t.Errorf(msgPrefix+" %d, expected error but got none", d.size)
				} else {
					if err.Error() != d.err {
						t.Errorf(msgPrefix+" %d, expected error but got %v", d.size, err.Error())
					}
				}
			}
		}
	}
}

func TestCheckCompatible(t *testing.T) {
	type test struct {
		stored, new   *ChainConfig
		headBlock     uint64
		headTimestamp uint64
		wantErr       *ConfigCompatError
	}
	var storedMaxCodeConfig0, storedMaxCodeConfig1, storedMaxCodeConfig2 []MaxCodeConfigStruct
	defaultRec := MaxCodeConfigStruct{big.NewInt(0), 24}
	rec1 := MaxCodeConfigStruct{big.NewInt(5), 32}
	rec2 := MaxCodeConfigStruct{big.NewInt(10), 40}
	rec3 := MaxCodeConfigStruct{big.NewInt(8), 40}

	storedMaxCodeConfig0 = append(storedMaxCodeConfig0, defaultRec)

	storedMaxCodeConfig1 = append(storedMaxCodeConfig1, defaultRec)
	storedMaxCodeConfig1 = append(storedMaxCodeConfig1, rec1)
	storedMaxCodeConfig1 = append(storedMaxCodeConfig1, rec2)

	storedMaxCodeConfig2 = append(storedMaxCodeConfig2, rec1)
	storedMaxCodeConfig2 = append(storedMaxCodeConfig2, rec2)

	var passedValidMaxConfig0 []MaxCodeConfigStruct
	passedValidMaxConfig0 = append(passedValidMaxConfig0, defaultRec)
	passedValidMaxConfig0 = append(passedValidMaxConfig0, rec1)

	var passedValidMaxConfig1 []MaxCodeConfigStruct
	passedValidMaxConfig1 = append(passedValidMaxConfig1, defaultRec)
	passedValidMaxConfig1 = append(passedValidMaxConfig1, rec1)
	passedValidMaxConfig1 = append(passedValidMaxConfig1, rec3)

	tests := []test{
		{stored: AllEthashProtocolChanges, new: AllEthashProtocolChanges, headBlock: 0, headTimestamp: 0, wantErr: nil},
		{stored: AllEthashProtocolChanges, new: AllEthashProtocolChanges, headBlock: 0, headTimestamp: uint64(time.Now().Unix()), wantErr: nil},
		{stored: AllEthashProtocolChanges, new: AllEthashProtocolChanges, headBlock: 100, wantErr: nil},
		{
			stored:    &ChainConfig{EIP150Block: big.NewInt(10)},
			new:       &ChainConfig{EIP150Block: big.NewInt(20)},
			headBlock: 9,
			wantErr:   nil,
		},
		{
			stored:    AllEthashProtocolChanges,
			new:       &ChainConfig{HomesteadBlock: nil},
			headBlock: 3,
			wantErr: &ConfigCompatError{
				What:          "Homestead fork block",
				StoredBlock:   big.NewInt(0),
				NewBlock:      nil,
				RewindToBlock: 0,
			},
		},
		{
			stored:    AllEthashProtocolChanges,
			new:       &ChainConfig{HomesteadBlock: big.NewInt(1)},
			headBlock: 3,
			wantErr: &ConfigCompatError{
				What:          "Homestead fork block",
				StoredBlock:   big.NewInt(0),
				NewBlock:      big.NewInt(1),
				RewindToBlock: 0,
			},
		},
		{
			stored:    &ChainConfig{HomesteadBlock: big.NewInt(30), EIP150Block: big.NewInt(10)},
			new:       &ChainConfig{HomesteadBlock: big.NewInt(25), EIP150Block: big.NewInt(20)},
			headBlock: 25,
			wantErr: &ConfigCompatError{
				What:          "EIP150 fork block",
				StoredBlock:   big.NewInt(10),
				NewBlock:      big.NewInt(20),
				RewindToBlock: 9,
			},
		},
		{
			stored:    &ChainConfig{ConstantinopleBlock: big.NewInt(30)},
			new:       &ChainConfig{ConstantinopleBlock: big.NewInt(30), PetersburgBlock: big.NewInt(30)},
			headBlock: 40,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{ConstantinopleBlock: big.NewInt(30)},
			new:       &ChainConfig{ConstantinopleBlock: big.NewInt(30), PetersburgBlock: big.NewInt(31)},
			headBlock: 40,
			wantErr: &ConfigCompatError{
				What:          "Petersburg fork block",
				StoredBlock:   nil,
				NewBlock:      big.NewInt(31),
				RewindToBlock: 30,
			},
		},
		{
			stored:    &ChainConfig{Istanbul: &IstanbulConfig{Ceil2Nby3Block: big.NewInt(10)}},
			new:       &ChainConfig{Istanbul: &IstanbulConfig{Ceil2Nby3Block: big.NewInt(20)}},
			headBlock: 4,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{Istanbul: &IstanbulConfig{Ceil2Nby3Block: big.NewInt(10)}},
			new:       &ChainConfig{Istanbul: &IstanbulConfig{Ceil2Nby3Block: big.NewInt(20)}},
			headBlock: 30,
			wantErr: &ConfigCompatError{
				What:          "Ceil 2N/3 fork block",
				StoredBlock:   big.NewInt(10),
				NewBlock:      big.NewInt(20),
				RewindToBlock: 9,
			},
		},
		{
			stored:    &ChainConfig{MaxCodeSizeChangeBlock: big.NewInt(10)},
			new:       &ChainConfig{MaxCodeSizeChangeBlock: big.NewInt(20)},
			headBlock: 30,
			wantErr: &ConfigCompatError{
				What:          "max code size change fork block",
				StoredBlock:   big.NewInt(10),
				NewBlock:      big.NewInt(20),
				RewindToBlock: 9,
			},
		},
		{
			stored:    &ChainConfig{MaxCodeSizeChangeBlock: big.NewInt(10)},
			new:       &ChainConfig{MaxCodeSizeChangeBlock: big.NewInt(20)},
			headBlock: 4,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{QIP714Block: big.NewInt(10)},
			new:       &ChainConfig{QIP714Block: big.NewInt(20)},
			headBlock: 30,
			wantErr: &ConfigCompatError{
				What:          "permissions fork block",
				StoredBlock:   big.NewInt(10),
				NewBlock:      big.NewInt(20),
				RewindToBlock: 9,
			},
		},
		{
			stored:    &ChainConfig{QIP714Block: big.NewInt(10)},
			new:       &ChainConfig{QIP714Block: big.NewInt(20)},
			headBlock: 4,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig0},
			new:       &ChainConfig{MaxCodeSizeConfig: nil},
			headBlock: 4,
			wantErr: &ConfigCompatError{
				What:          "genesis file missing max code size information",
				StoredBlock:   big.NewInt(4),
				NewBlock:      big.NewInt(4),
				RewindToBlock: 3,
			},
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig0},
			new:       &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig0},
			headBlock: 4,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig0},
			new:       &ChainConfig{MaxCodeSizeConfig: passedValidMaxConfig0},
			headBlock: 10,
			wantErr: &ConfigCompatError{
				What:          "maxCodeSizeConfig data incompatible. updating maxCodeSize for past",
				StoredBlock:   big.NewInt(10),
				NewBlock:      big.NewInt(10),
				RewindToBlock: 9,
			},
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig0},
			new:       &ChainConfig{MaxCodeSizeConfig: passedValidMaxConfig0},
			headBlock: 4,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig1},
			new:       &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig1},
			headBlock: 12,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig1},
			new:       &ChainConfig{MaxCodeSizeConfig: passedValidMaxConfig1},
			headBlock: 12,
			wantErr: &ConfigCompatError{
				What:          "maxCodeSizeConfig data incompatible. maxCodeSize historical data does not match",
				StoredBlock:   big.NewInt(12),
				NewBlock:      big.NewInt(12),
				RewindToBlock: 11,
			},
		},
		{
			stored:    &ChainConfig{MaxCodeSize: 32},
			new:       &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig2},
			headBlock: 8,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSize: 32},
			new:       &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig2},
			headBlock: 15,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{MaxCodeSize: 32, MaxCodeSizeChangeBlock: big.NewInt(10)},
			new:       &ChainConfig{MaxCodeSizeConfig: storedMaxCodeConfig1},
			headBlock: 15,
			wantErr:   nil,
		},
		{
			stored:    &ChainConfig{ConstantinopleBlock: big.NewInt(30)},
			new:       &ChainConfig{ConstantinopleBlock: big.NewInt(30), PetersburgBlock: big.NewInt(30)},
			headBlock: 40,
			wantErr:   nil,
		},
		{
			stored:        &ChainConfig{ShanghaiTime: newUint64(10)},
			new:           &ChainConfig{ShanghaiTime: newUint64(20)},
			headTimestamp: 9,
			wantErr:       nil,
		},
		{
			stored:        &ChainConfig{ShanghaiTime: newUint64(10)},
			new:           &ChainConfig{ShanghaiTime: newUint64(20)},
			headTimestamp: 25,
			wantErr: &ConfigCompatError{
				What:         "Shanghai fork timestamp",
				StoredTime:   newUint64(10),
				NewTime:      newUint64(20),
				RewindToTime: 9,
			},
		},
	}

	for _, test := range tests {
		err := test.stored.CheckCompatible(test.new, test.headBlock, test.headTimestamp, false)
		if !reflect.DeepEqual(err, test.wantErr) {
			t.Errorf("error mismatch:\nstored: %v\nnew: %v\nheadBlock: %v\nheadTimestamp: %v\nerr: %v\nwant: %v", test.stored, test.new, test.headBlock, test.headTimestamp, err, test.wantErr)
		}
	}
}

func TestConfigRules(t *testing.T) {
	c := &ChainConfig{
		LondonBlock:  new(big.Int),
		ShanghaiTime: newUint64(500),
	}
	var stamp uint64
	if r := c.Rules(big.NewInt(0), true, stamp); r.IsShanghai {
		t.Errorf("expected %v to not be shanghai", stamp)
	}
	stamp = 500
	if r := c.Rules(big.NewInt(0), true, stamp); !r.IsShanghai {
		t.Errorf("expected %v to be shanghai", stamp)
	}
	stamp = math.MaxInt64
	if r := c.Rules(big.NewInt(0), true, stamp); !r.IsShanghai {
		t.Errorf("expected %v to be shanghai", stamp)
	}
}

func TestTimestampCompatError(t *testing.T) {
	require.Equal(t, new(ConfigCompatError).Error(), "")

	errWhat := "Shanghai fork timestamp"
	require.Equal(t, newTimestampCompatError(errWhat, nil, newUint64(1681338455)).Error(),
		"mismatching Shanghai fork timestamp in database (have timestamp nil, want timestamp 1681338455, rewindto timestamp 1681338454)")

	require.Equal(t, newTimestampCompatError(errWhat, newUint64(1681338455), nil).Error(),
		"mismatching Shanghai fork timestamp in database (have timestamp 1681338455, want timestamp nil, rewindto timestamp 1681338454)")

	require.Equal(t, newTimestampCompatError(errWhat, newUint64(1681338455), newUint64(600624000)).Error(),
		"mismatching Shanghai fork timestamp in database (have timestamp 1681338455, want timestamp 600624000, rewindto timestamp 600623999)")

	require.Equal(t, newTimestampCompatError(errWhat, newUint64(0), newUint64(1681338455)).Error(),
		"mismatching Shanghai fork timestamp in database (have timestamp 0, want timestamp 1681338455, rewindto timestamp 0)")
}

// The Prague fork needs the Cancun fork before it, its blob schedule is checked, and the schedule of a chain which has
// none is the default of its forks. A config without a Prague time is what it was.
func TestPragueConfig(t *testing.T) {
	zero := big.NewInt(0)
	newConfig := func(cancun, prague *uint64) *ChainConfig {
		return &ChainConfig{
			ChainID: big.NewInt(1), HomesteadBlock: zero, EIP150Block: zero, EIP155Block: zero, EIP158Block: zero,
			ByzantiumBlock: zero, ConstantinopleBlock: zero, PetersburgBlock: zero, IstanbulBlock: zero, BerlinBlock: zero,
			LondonBlock: zero, ShanghaiTime: newUint64(0), CancunTime: cancun, PragueTime: prague,
		}
	}
	if err := newConfig(nil, nil).CheckConfigForkOrder(); err != nil {
		t.Errorf("a chain without the forks: %v", err)
	}
	if err := newConfig(newUint64(0), nil).CheckConfigForkOrder(); err != nil {
		t.Errorf("a chain with Cancun and without a blob schedule: %v", err)
	}
	if err := newConfig(newUint64(0), newUint64(100)).CheckConfigForkOrder(); err != nil {
		t.Errorf("a chain with Prague: %v", err)
	}
	if err := newConfig(nil, newUint64(100)).CheckConfigForkOrder(); err == nil {
		t.Errorf("Prague without Cancun is accepted")
	}
	if err := newConfig(newUint64(100), newUint64(50)).CheckConfigForkOrder(); err == nil {
		t.Errorf("Prague before Cancun is accepted")
	}
	bad := newConfig(newUint64(0), newUint64(100))
	bad.BlobScheduleConfig = &BlobScheduleConfig{Prague: &BlobConfig{Target: 1, Max: 2}}
	if err := bad.CheckConfigForkOrder(); err == nil {
		t.Errorf("a blob schedule without an update fraction is accepted")
	}
	ok := newConfig(newUint64(0), newUint64(100))
	ok.BlobScheduleConfig = DefaultBlobSchedule
	if err := ok.CheckConfigForkOrder(); err != nil {
		t.Errorf("the default blob schedule: %v", err)
	}
	// the rules follow the times, and the later fork has the earlier one
	rules := ok.Rules(big.NewInt(1), true, 100)
	if !rules.IsPrague || !rules.IsCancun || !rules.IsShanghai {
		t.Errorf("rules at the fork: %+v", rules)
	}
	if rules := ok.Rules(big.NewInt(1), true, 99); rules.IsPrague || !rules.IsCancun {
		t.Errorf("rules before the fork: %+v", rules)
	}
	// the fork is part of the fork id
	compat := newConfig(newUint64(0), newUint64(100))
	other := newConfig(newUint64(0), newUint64(200))
	if err := compat.CheckCompatible(other, 1, 150, false); err == nil {
		t.Errorf("a Prague time which moves after the fork is accepted")
	}
	if err := compat.CheckCompatible(other, 1, 50, false); err != nil {
		t.Errorf("a Prague time which moves before the fork: %v", err)
	}
}
