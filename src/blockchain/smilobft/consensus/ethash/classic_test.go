package ethash

import (
	"encoding/json"
	"math/big"
	"os"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// realHeader is a header of the real chain, fetched from public RPC on 2026-12-12 (docs/local/scripts/etc-vectors.py).
type realHeader struct {
	Number     hexutil.Uint64 `json:"number"`
	Timestamp  hexutil.Uint64 `json:"timestamp"`
	Difficulty *hexutil.Big   `json:"difficulty"`
	UncleHash  common.Hash    `json:"sha3Uncles"`
	Miner      common.Address `json:"miner"`
	Hash       common.Hash    `json:"hash"`
	ParentHash common.Hash    `json:"parentHash"`
}

func (r realHeader) header() *types.Header {
	return &types.Header{Number: new(big.Int).SetUint64(uint64(r.Number)), Time: uint64(r.Timestamp), Difficulty: r.Difficulty.ToInt(),
		UncleHash: r.UncleHash, Coinbase: r.Miner}
}

func loadHeaders(t *testing.T, file string) map[uint64]realHeader {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var list []realHeader
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	out := map[uint64]realHeader{}
	for _, h := range list {
		out[uint64(h.Number)] = h
	}
	return out
}

// The difficulty of the real blocks of Ethereum Classic and Mordor: our rules give the difficulty of every block from its
// parent. The blocks are the ones around every fork and rule (the pause of ECIP-1010, the disposal, Atlantis, ...) and
// random ones of every million, so a rule which is off by one block or one constant shows.
func TestClassicDifficultyOfRealBlocks(t *testing.T) {
	for name, tt := range map[string]struct {
		file   string
		config *params.ChainConfig
	}{
		"classic": {"etc-headers.json", params.ClassicChainConfig},
		"mordor":  {"mordor-headers.json", params.MordorChainConfig},
	} {
		headers := loadHeaders(t, tt.file)
		var numbers []uint64
		for n := range headers {
			numbers = append(numbers, n)
		}
		sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
		checked := 0
		for _, n := range numbers {
			parent, ok := headers[n-1]
			if !ok || n == 0 {
				continue
			}
			child := headers[n]
			if child.ParentHash != parent.Hash {
				t.Fatalf("%s: block %d is not the child of the block %d in the data", name, n, n-1)
			}
			got := CalcDifficulty(tt.config, uint64(child.Timestamp), parent.header())
			if got.Cmp(child.Difficulty.ToInt()) != 0 {
				t.Errorf("%s block %d: difficulty %v, the chain has %v", name, n, got, child.Difficulty.ToInt())
			}
			checked++
		}
		if checked < 100 {
			t.Fatalf("%s: only %d blocks checked", name, checked)
		}
		t.Logf("%s: %d blocks checked", name, checked)
	}
}

// The rules of ECIP-1017 with the numbers of the ECIP and of the real chain (the miner of a block of the era k got 5 x 0.8^k).
func TestClassicRewardsOfTheEras(t *testing.T) {
	// the eras far from the first ones, exact (the reward is 5e18 x 4^era / 5^era in one division): the worked value of an era is computed
	// here with the formula, not with the code under test
	for _, era := range []int64{6, 21, 99, 150, 199} {
		want := new(big.Int).Exp(big.NewInt(4), big.NewInt(era), nil)
		want.Mul(want, big.NewInt(5e18))
		want.Div(want, new(big.Int).Exp(big.NewInt(5), big.NewInt(era), nil))
		number := new(big.Int).Add(new(big.Int).Mul(big.NewInt(era), big.NewInt(5_000_000)), big.NewInt(1))
		got, _ := ClassicRewards(params.ClassicChainConfig, &types.Header{Number: number}, nil)
		if got.ToBig().Cmp(want) != 0 {
			t.Errorf("era %d: reward %s, want %s", era, got, want)
		}
		if era >= 150 && got.IsZero() == (want.Sign() != 0) {
			t.Errorf("era %d: zero or not", era)
		}
	}
	// an era of the length 1 is the one of core-geth (the era of the block n is n), a length of 0 or less has no era
	if got := ClassicEra(big.NewInt(7), big.NewInt(1)); got != 7 {
		t.Errorf("era length 1: %d", got)
	}
	if got := ClassicEra(big.NewInt(7), big.NewInt(0)); got != 0 {
		t.Errorf("era length 0: %d", got)
	}
	// the first block of ECIP-1017 later than the first era: the block of ECIP-1017 is in the era which is its own (3.2 ETC at the
	// block 5 with eras of 2), not the 5 ETC of before
	late := &params.ChainConfig{PoW: &params.PoWConfig{Classic: &params.ClassicConfig{ECIP1017Block: big.NewInt(5), ECIP1017EraRounds: big.NewInt(2)}}}
	if r, _ := ClassicRewards(late, &types.Header{Number: big.NewInt(5)}, nil); r.Cmp(uint256.NewInt(3_200_000_000_000_000_000)) != 0 {
		t.Errorf("the block of ECIP-1017 at the era 2: %s", r)
	}
	if r, _ := ClassicRewards(late, &types.Header{Number: big.NewInt(4)}, nil); r.Cmp(uint256.NewInt(5_000_000_000_000_000_000)) != 0 {
		t.Errorf("the block before ECIP-1017: %s", r)
	}
	mainnet := params.ClassicChainConfig
	eth := func(s string) *uint256.Int {
		v, _ := new(big.Int).SetString(s, 10)
		return uint256.MustFromBig(v)
	}
	for _, tt := range []struct {
		number uint64
		want   string
	}{
		{1, "5000000000000000000"}, {5_000_000, "5000000000000000000"}, // the last block of the era 0
		{5_000_001, "4000000000000000000"}, {10_000_000, "4000000000000000000"},
		{10_000_001, "3200000000000000000"}, {15_000_001, "2560000000000000000"}, {20_000_001, "2048000000000000000"},
		{25_000_001, "1638400000000000000"}, {30_000_001, "1310720000000000000"},
	} {
		reward, _ := ClassicRewards(mainnet, &types.Header{Number: new(big.Int).SetUint64(tt.number)}, nil)
		if reward.Cmp(eth(tt.want)) != 0 {
			t.Errorf("block %d: reward %s, want %s", tt.number, reward, tt.want)
		}
	}
	// the uncles: era 0 pays by the depth (7/8 .. 1/8 of 5 ETC) and the miner 1/32 more for each; later eras pay the uncle miner
	// 1/32 of the reward of the era, whatever the depth, and the miner the same for each uncle
	for _, tt := range []struct {
		block, uncle        uint64
		winner, uncleReward string
	}{
		{1000, 997, "5156250000000000000", "3125000000000000000"},             // depth 3 in the era 0: 5 + 5/32, (997+8-1000)/8 x 5
		{1000, 999, "5156250000000000000", "4375000000000000000"},             // depth 1: 7/8 x 5
		{1000, 993, "5156250000000000000", "625000000000000000"},              // depth 7: 1/8 x 5
		{5_000_100, 5_000_098, "4125000000000000000", "125000000000000000"},   // the era 1: 4 + 4/32, 4/32
		{10_000_100, 10_000_095, "3300000000000000000", "100000000000000000"}, // the era 2: 3.2 + 3.2/32, 3.2/32
	} {
		reward, uncles := ClassicRewards(mainnet, &types.Header{Number: new(big.Int).SetUint64(tt.block)},
			[]*types.Header{{Number: new(big.Int).SetUint64(tt.uncle)}})
		if reward.Cmp(eth(tt.winner)) != 0 || uncles[0].Cmp(eth(tt.uncleReward)) != 0 {
			t.Errorf("block %d uncle %d: winner %s uncle %s, want %s %s", tt.block, tt.uncle, reward, uncles[0], tt.winner, tt.uncleReward)
		}
	}
	// two uncles
	reward, uncles := ClassicRewards(mainnet, &types.Header{Number: big.NewInt(6_000_000)},
		[]*types.Header{{Number: big.NewInt(5_999_999)}, {Number: big.NewInt(5_999_990)}})
	if reward.Cmp(eth("4250000000000000000")) != 0 || uncles[0].Cmp(eth("125000000000000000")) != 0 || uncles[1].Cmp(eth("125000000000000000")) != 0 {
		t.Errorf("two uncles: %s %s %s", reward, uncles[0], uncles[1])
	}
	// the era length of Mordor is 2,000,000 and the era of the block 0 is 0
	if got := ClassicEra(big.NewInt(2_000_000), big.NewInt(2_000_000)); got != 0 {
		t.Errorf("era of 2,000,000 on Mordor: %d", got)
	}
	if got := ClassicEra(big.NewInt(2_000_001), big.NewInt(2_000_000)); got != 1 {
		t.Errorf("era of 2,000,001 on Mordor: %d", got)
	}
	if got := ClassicEra(big.NewInt(0), big.NewInt(2_000_000)); got != 0 {
		t.Errorf("era of the genesis: %d", got)
	}
	// a block so late that the reward is zero does not overflow or take time
	if r, _ := ClassicRewards(mainnet, &types.Header{Number: new(big.Int).Lsh(big.NewInt(1), 62)}, nil); !r.IsZero() {
		t.Errorf("the reward of the era 10^12 is %s", r)
	}
	// before ECIP-1017 and without it: 5 ETC, the uncles of Ethereum
	pre := &params.ChainConfig{PoW: &params.PoWConfig{Classic: &params.ClassicConfig{}}}
	if r, _ := ClassicRewards(pre, &types.Header{Number: big.NewInt(9_000_000)}, nil); r.Cmp(eth("5000000000000000000")) != 0 {
		t.Errorf("without ECIP-1017: %s", r)
	}
}

// The balances of the real blocks of Mordor (an archive node): the miner of a block without transactions gets exactly the reward
// of our rules, an uncle miner his reward. The blocks are of every era, with 0, 1 and 2 uncles when the sample has them.
func TestClassicRewardsOfRealMordorBlocks(t *testing.T) {
	testClassicRewardsOfRealBlocks(t, "mordor-rewards.json", params.MordorChainConfig, 20)
}

// The same on the main network of Ethereum Classic (an archive node): the eras 0 to 5, the first block of an era, blocks with uncles.
func TestClassicRewardsOfRealEthereumClassicBlocks(t *testing.T) {
	testClassicRewardsOfRealBlocks(t, "etc-rewards.json", params.ClassicChainConfig, 40)
}

func testClassicRewardsOfRealBlocks(t *testing.T, file string, config *params.ChainConfig, min int) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Number uint64         `json:"number"`
		Miner  common.Address `json:"miner"`
		Txs    int            `json:"txs"`
		Uncles []struct {
			Number uint64         `json:"number"`
			Miner  common.Address `json:"miner"`
		} `json:"uncles"`
		After, Before []hexutil.Big
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	checked, withUncles := 0, 0
	for _, r := range rows {
		if r.Txs != 0 {
			continue
		}
		header := &types.Header{Number: new(big.Int).SetUint64(r.Number)}
		var uncles []*types.Header
		for _, u := range r.Uncles {
			uncles = append(uncles, &types.Header{Number: new(big.Int).SetUint64(u.Number), Coinbase: u.Miner})
		}
		winner, uncleRewards := ClassicRewards(config, header, uncles)
		want := map[common.Address]*big.Int{r.Miner: winner.ToBig()}
		for i, u := range r.Uncles {
			if want[u.Miner] == nil {
				want[u.Miner] = new(big.Int)
			}
			want[u.Miner] = new(big.Int).Add(want[u.Miner], uncleRewards[i].ToBig())
		}
		accounts := append([]common.Address{r.Miner}, func() []common.Address {
			var a []common.Address
			for _, u := range r.Uncles {
				a = append(a, u.Miner)
			}
			return a
		}()...)
		for i, a := range accounts {
			delta := new(big.Int).Sub(r.After[i].ToInt(), r.Before[i].ToInt())
			if delta.Cmp(want[a]) != 0 {
				t.Errorf("block %d account %x: the balance rose by %v, our rules give %v", r.Number, a, delta, want[a])
			}
		}
		checked++
		if len(r.Uncles) > 0 {
			withUncles++
		}
	}
	if checked < min {
		t.Fatalf("only %d blocks checked", checked)
	}
	t.Logf("%d blocks checked, %d with uncles", checked, withUncles)
}
