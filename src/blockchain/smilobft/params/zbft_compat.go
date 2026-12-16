package params

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"
)

// zbftForkKey is what a recovery fork says: its members and the stakers it ejects (the block is the key of the map).
func zbftForkKey(f ZBFTRecoveryFork) string {
	eject := f.Eject
	if len(eject) == 0 {
		eject = nil // "eject": [] in a file and no field in the stored config are the same fork
	}
	keys := f.Keys
	if len(keys) == 0 {
		keys = nil
	}
	raw, _ := json.Marshal(struct {
		Members []ZBFTRecoveryMember
		Eject   []common.Address
		Keys    []ZBFTRecoveryMember
	}{f.Members, eject, keys})
	return string(raw)
}

// checkZBFTCompatible is the compatibility of the recovery forks of a stored config with the ones of a new config for a chain whose head
// is `head`: a fork at a block which the chain has already reached can not be added, removed or changed (the blocks from it on were made
// under the other committee), so the chain is rewound to the block before it. A fork above the head is free to change: it is how the
// operators agree on a recovery.
func (c *ChainConfig) checkZBFTCompatible(newcfg *ChainConfig, head *big.Int) *ConfigCompatError {
	if c.ZBFT == nil || newcfg.ZBFT == nil {
		return nil
	}
	stored, fresh := map[uint64]string{}, map[uint64]string{}
	var blocks []uint64
	for _, f := range c.ZBFT.RecoveryForks {
		stored[f.Block] = zbftForkKey(f)
		blocks = append(blocks, f.Block)
	}
	for _, f := range newcfg.ZBFT.RecoveryForks {
		fresh[f.Block] = zbftForkKey(f)
		blocks = append(blocks, f.Block)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i] < blocks[j] })
	for _, b := range blocks {
		s, inStored := stored[b]
		n, inNew := fresh[b]
		if inStored && inNew && s == n {
			continue
		}
		var sb, nb *big.Int
		if inStored {
			sb = new(big.Int).SetUint64(b)
		}
		if inNew {
			nb = new(big.Int).SetUint64(b)
		}
		// a fork at the same block with other members or ejections is as incompatible as one which moved: it is the block which counts
		if isForked(sb, head) || isForked(nb, head) {
			return newBlockCompatError("ZBFT recovery fork", sb, nb)
		}
	}
	return nil
}

// CheckChange is the rule for a new config of a chain which has blocks: the parameters of the engine (the keys of the config but the
// recovery forks, which have their own rule in CheckCompatible) can not change, because every block was made under them. An error
// says which side differs.
func (c *ZBFTConfig) CheckChange(newcfg *ZBFTConfig) error {
	if c == nil && newcfg == nil {
		return nil
	}
	if c == nil || newcfg == nil {
		return fmt.Errorf("zbft: the consensus engine of a chain with blocks can not change")
	}
	strip := func(z *ZBFTConfig) ([]byte, error) {
		cp := *z
		cp.RecoveryForks = nil
		// a key which is left out and the same key with its default are the same parameter
		cp.Transport = ""
		cp.SlashEquivocationBps, cp.SlashRevealBps, cp.ReporterShareBps, cp.JailTerms = cp.Slashing()
		cp.SlashCorrelationBps = cp.CorrelationBps()
		cp.LotteryWinners, cp.LotteryWindowMS = cp.LotteryParams()
		cp.EpochPeriod = cp.EpochPeriodBlocks()
		cp.TermFreeze = cp.TermFreezeBlocks()
		cp.MaxCommitteeSize = uint64(cp.MaxCommittee())
		if cp.SlashRuleBps > 0 {
			cp.InnocenceWindow, cp.AccountabilityRange, cp.AccountabilityDelta = cp.Accountability()
		}
		if cp.Oracle != nil {
			o := cp.Oracle.Resolved()
			cp.Oracle = &o
		}
		if cp.MinSample == 1 {
			cp.MinSample = 0 // the least sample of one block is the default
		}
		if cp.StageB != nil {
			sb := *cp.StageB // a copy: the config of the caller is not changed
			if sb.RotationBps == StageBRotationBps {
				sb.RotationBps = 0
			}
			if sb.SettleBlocks == StageBSettle {
				sb.SettleBlocks = 0
			}
			if sb.AnonRegisters == StageBAnonRegisters {
				sb.AnonRegisters = 0
			}
			if sb.AnonOther == StageBAnonOther {
				sb.AnonOther = 0
			}
			if sb.MinSeats == StageBMinSeats {
				sb.MinSeats = 0
			}
			cp.StageB = &sb
		}
		return json.Marshal(&cp)
	}
	a, err := strip(c)
	if err != nil {
		return err
	}
	b, err := strip(newcfg)
	if err != nil {
		return err
	}
	if !bytes.Equal(a, b) {
		return fmt.Errorf("zbft: the parameters of a chain with blocks can not change (only the recovery forks can): stored %s, new %s", a, b)
	}
	return nil
}
