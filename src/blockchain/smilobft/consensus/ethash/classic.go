package ethash

import (
	"math/big"

	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The rules of Ethereum Classic for the difficulty and the rewards (params.ClassicConfig). They are the ones of
// core-geth (params/mutations/rewards*.go, consensus/ethash/consensus.go), checked on real blocks of ETC and Mordor.

// calcDifficultyClassic is the difficulty of the block after the parent on a chain of Ethereum Classic:
//   - the adjustment: Frontier, Homestead (EIP-2) from homesteadBlock, EIP-100 (the uncles of the parent) from byzantiumBlock;
//   - the minimum 131072;
//   - the bomb 2^(period - 2) with period = ref / 100000: ref is the block number, but ECIP-1010 stops it at the pause block
//     for `length` blocks and takes `length` from the later blocks; ECIP-1041 removes it from its block on. There are no
//     delays of Ethereum (EIP-649, 1234, 2384, 3554) and no London.
func calcDifficultyClassic(config *params.ChainConfig, time uint64, parent *types.Header) *big.Int {
	next := new(big.Int).Add(parent.Number, big1)
	out := new(big.Int)
	delta := new(big.Int).Sub(new(big.Int).SetUint64(time), new(big.Int).SetUint64(parent.Time))
	adjust := new(big.Int).Div(parent.Difficulty, params.DifficultyBoundDivisor)
	switch {
	case config.IsByzantium(next):
		// EIP-100: diff = parent + parent/2048 * max((2 if uncles else 1) - delta // 9, -99)
		x := new(big.Int).Div(delta, big9)
		if parent.UncleHash == types.EmptyUncleHash {
			x.Sub(big1, x)
		} else {
			x.Sub(big2, x)
		}
		if x.Cmp(bigMinus99) < 0 {
			x.Set(bigMinus99)
		}
		out.Mul(adjust, x)
		out.Add(out, parent.Difficulty)
	case config.IsHomestead(next):
		// EIP-2: diff = parent + parent/2048 * max(1 - delta // 10, -99)
		x := new(big.Int).Div(delta, big10)
		x.Sub(big1, x)
		if x.Cmp(bigMinus99) < 0 {
			x.Set(bigMinus99)
		}
		out.Mul(adjust, x)
		out.Add(out, parent.Difficulty)
	default:
		// Frontier: up by parent/2048 when the block came in under 13 seconds, down otherwise
		if delta.Cmp(params.DurationLimit) < 0 {
			out.Add(parent.Difficulty, adjust)
		} else {
			out.Sub(parent.Difficulty, adjust)
		}
	}
	if out.Cmp(params.MinimumDifficulty) < 0 {
		out.Set(params.MinimumDifficulty)
	}
	cl := config.PoW.Classic
	if cl.ECIP1041Block != nil && next.Cmp(cl.ECIP1041Block) >= 0 {
		return out // ECIP-1041: no bomb
	}
	ref := new(big.Int).Set(next)
	if cl.ECIP1010PauseBlock != nil && next.Cmp(cl.ECIP1010PauseBlock) >= 0 {
		if end := new(big.Int).Add(cl.ECIP1010PauseBlock, cl.ECIP1010Length); next.Cmp(end) < 0 {
			ref.Set(cl.ECIP1010PauseBlock) // the pause: the bomb stays where it was
		} else {
			ref.Sub(next, cl.ECIP1010Length) // after it: as if the pause had not been
		}
	}
	period := ref.Div(ref, expDiffPeriod)
	if period.Cmp(big1) > 0 {
		out.Add(out, new(big.Int).Exp(big2, period.Sub(period, big2), nil))
	}
	return out
}

var (
	big8u  = uint256.NewInt(8)
	big32u = uint256.NewInt(32)
	// the era rewards go to zero long before this: 5e18 * 4^era / 5^era < 1 from the era 196
	maxClassicEra = uint64(200)
)

// ClassicEra is the era of a block for the length of an era (ECIP-1017: the era 0 are the blocks 1..eraRounds). It is the function of
// core-geth (GetBlockEra): the block less its rest in the era, divided by the length (the same as (number-1)/eraRounds for a length of
// 2 or more).
func ClassicEra(number, eraRounds *big.Int) uint64 {
	if number.Sign() < 1 || eraRounds.Sign() < 1 {
		return 0
	}
	rest := new(big.Int).Mod(new(big.Int).Sub(number, big1), eraRounds)
	era := new(big.Int).Sub(number, rest)
	era.Div(era, eraRounds)
	if !era.IsUint64() || era.Uint64() > maxClassicEra {
		return maxClassicEra
	}
	return era.Uint64()
}

// classicWinnerReward is the reward of the block of an era: 5 ETC x (4/5)^era, in one division as core-geth does.
func classicWinnerReward(era uint64) *uint256.Int {
	if era == 0 {
		return new(uint256.Int).Set(FrontierBlockReward)
	}
	if era >= maxClassicEra {
		return new(uint256.Int)
	}
	r := new(big.Int).Exp(big.NewInt(4), new(big.Int).SetUint64(era), nil)
	r.Mul(r, FrontierBlockReward.ToBig())
	r.Div(r, new(big.Int).Exp(big.NewInt(5), new(big.Int).SetUint64(era), nil))
	return uint256.MustFromBig(r)
}

// ClassicRewards returns the reward of the miner of the block and the rewards of the miners of the uncles on a chain of
// Ethereum Classic. Before ECIP-1017 they are the rules of Ethereum with 5 ETC. From it: era = (n-1) / eraRounds, the winner gets
// 5 x (4/5)^era and 1/32 of it for each uncle; the miner of an uncle gets 1/32 of it whatever the depth is (era 0: 7/8 .. 1/8 of
// 5 ETC by the depth, as before).
func ClassicRewards(config *params.ChainConfig, header *types.Header, uncles []*types.Header) (*uint256.Int, []*uint256.Int) {
	cl := config.PoW.Classic
	era := uint64(0)
	if cl.ECIP1017Block != nil && header.Number.Cmp(cl.ECIP1017Block) >= 0 {
		era = ClassicEra(header.Number, cl.ECIP1017EraRounds)
	}
	winner := classicWinnerReward(era)
	perUncle := new(uint256.Int).Div(winner, big32u)
	reward := new(uint256.Int).Set(winner)
	hNum, _ := uint256.FromBig(header.Number)
	uncleRewards := make([]*uint256.Int, len(uncles))
	for i, uncle := range uncles {
		if era == 0 {
			uNum, _ := uint256.FromBig(uncle.Number)
			r := new(uint256.Int).Add(uNum, big8u)
			r.Sub(r, hNum)
			r.Mul(r, winner)
			r.Div(r, big8u)
			uncleRewards[i] = r
		} else {
			uncleRewards[i] = new(uint256.Int).Set(perUncle)
		}
		reward.Add(reward, perUncle)
	}
	return reward, uncleRewards
}

func accumulateClassicRewards(config *params.ChainConfig, st *state.StateDB, header *types.Header, uncles []*types.Header) {
	reward, uncleRewards := ClassicRewards(config, header, uncles)
	for i, uncle := range uncles {
		st.AddBalance(uncle.Coinbase, uncleRewards[i], header.Number, tracing.BalanceIncreaseRewardMineUncle)
	}
	st.AddBalance(header.Coinbase, reward, header.Number, tracing.BalanceIncreaseRewardMineBlock)
}
