//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

// The rules of the paper on a stage B chain (operation 0x16, round 31 of #252): the keys have no staker, an accusation carries a bond, the
// verdict is a rate. Terms of 600 blocks and an unbonding period of 250 (the windows of an accusation must fit in it, params/zbft_stageb.go),
// so the whole test runs inside the term 0.
const (
	rulesTermLength  = 600
	rulesUnbonding   = 250
	rulesWindow      = 20
	rulesRuleBps     = 2000
	rulesReportBond  = 3_000_000_000_000_000 // 0.003 coin: not below the reward
	rulesReportAward = 1_000_000_000_000_000 // 0.001 coin
)

// withRules turns the rules of the paper on, with a longer term (the unbonding period must be long enough for the windows of an accusation).
func withRules() liveOption {
	return func(_ *network, z *params.ZBFTConfig, b *params.ZBFTStageB) {
		z.TermLength, z.UnbondingPeriod = rulesTermLength, rulesUnbonding
		z.SlashRuleBps, z.InnocenceWindow, z.AccountabilityRange, z.AccountabilityDelta = rulesRuleBps, rulesWindow, 128, 5
		b.ReportBond, b.ReportReward = big.NewInt(rulesReportBond), big.NewInt(rulesReportAward)
	}
}

type liveVerdict struct {
	Guilty bool           `json:"guilty"`
	Rate   hexutil.Uint64 `json:"rate"`
}

type liveAccusation struct {
	Rule     string         `json:"rule"`
	Reported uint64         `json:"reported"`
	Due      uint64         `json:"due"`
	Reporter common.Address `json:"reporter"`
}

// gasCostIn is the gas coin the transactions of an account paid in a block.
func gasCostIn(t *testing.T, n *node, block uint64, from common.Address) *big.Int {
	t.Helper()
	sum := new(big.Int)
	var blk liveBlock
	require.NoError(t, n.client.Call(&blk, "eth_getBlockByNumber", hexutil.EncodeUint64(block), true))
	for _, tx := range blk.Transactions {
		if tx.From != from {
			continue
		}
		var rec liveReceipt
		require.NoError(t, n.client.Call(&rec, "eth_getTransactionReceipt", tx.Hash))
		sum.Add(sum, new(big.Int).Mul(new(big.Int).SetUint64(uint64(rec.GasUsed)), tx.GasPrice.ToInt()))
	}
	return sum
}

// A key which prevotes for a value nobody proposed (the rule PVN) is accused by the others, can not answer, and is marked guilty when the
// window ends: the accuser has its bond back with the reward of a reporter, from the pool of the term of the key, in the block which settles
// it. The honest keys are never guilty, and the account of the stage holds exactly what the notes, the pools and the bonds are owed.
func TestZBFTStageBRulesPunishAnUnjustifiedPrevoteLive(t *testing.T) {
	tl := buildLiveTools(t)
	lc := startLiveStageBNetwork(t, tl, withRules(), withByzantineMode(3, "prevote-unknown", 40), withReportReward(rulesReportAward))
	nodes := lc.nw.nodes
	watchReserve(t, nodes[0])
	acct := lc.sender(t, 0, nodes[0])
	byzantine := crypto.PubkeyToAddress(lc.nodes[3].seal.PublicKey)

	waitForBlock(t, nodes, 4)
	require.NotNil(t, stageBOf(t, nodes[0], nil).Rules, "the chain enforces the rules")
	// the pool of the term 0: three transactions at 100 gwei (21000 gas each) are 0.0063 coin, above the reward of the reporter
	for i := 0; i < 3; i++ {
		sendAndWaitStatus(t, nodes, 0, map[string]interface{}{
			"from": acct.address, "to": nodes[0].address, "value": "0x1", "gas": "0x5208", "gasPrice": "0x174876e800",
		}, 1)
	}
	var pool struct {
		Pool *hexutil.Big `json:"pool"`
	}
	require.NoError(t, nodes[0].client.Call(&pool, "zbft_getRewardPool", 0))
	poolBefore := pool.Pool.ToInt()
	require.Greater(t, poolBefore.Cmp(big.NewInt(rulesReportAward)), 0)

	// the accusation is seen on the chain, with its bond, and then the key is guilty
	var acc *liveAccusation
	sawBond := false
	eventually(t, 6*time.Minute, "the byzantine key is accused and then guilty", func() error {
		var a *liveAccusation
		if err := nodes[0].client.Call(&a, "zbft_getAccusation", byzantine); err == nil && a != nil {
			acc = a
			require.Equal(t, "PVN", a.Rule)
			info := stageBOf(t, nodes[0], nil)
			if info.Rules.Bonds.ToInt().Sign() > 0 {
				sawBond = true
			}
		}
		var v liveVerdict
		if err := nodes[0].client.Call(&v, "zbft_getVerdict", byzantine); err != nil {
			return err
		}
		if !v.Guilty {
			return fmt.Errorf("not guilty yet")
		}
		return nil
	})
	require.NotNil(t, acc, "the key was accused before it was guilty")
	require.True(t, sawBond, "the bond of the accusation was held by the account while it waited")
	for i, n := range nodes {
		var v liveVerdict
		eventually(t, time.Minute, fmt.Sprintf("the verdict on node %d", i), func() error {
			if err := n.client.Call(&v, "zbft_getVerdict", byzantine); err != nil {
				return err
			}
			if !v.Guilty {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
		require.Equal(t, uint64(rulesRuleBps), uint64(v.Rate), "the rate of a breach of the rules, the first key of the term (node %d)", i)
	}
	for i := 0; i < 3; i++ {
		for j, n := range nodes {
			require.False(t, isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[i].seal.PublicKey)), "the key of node %d is honest (asked of node %d)", i, j)
		}
	}

	// the accusations are transactions with the operation 0x16 and the bond as their value; the first one in a block stands, the others of the
	// nodes revert (one accusation for a key at a time) and have their bond back
	head := mustBlock(t, nodes[0])
	accusations := opsIn(t, nodes[0], 40, head, 0x16)
	require.NotEmpty(t, accusations)
	stood := 0
	for _, a := range accusations {
		require.True(t, isAccountOf(nodes, a.from), "an accusation comes from the account of a node")
		if a.status == 1 {
			require.Equal(t, int64(rulesReportBond), a.value.Int64(), "an accusation carries exactly the bond")
		}
	}
	for _, a := range accusations {
		if a.block == acc.Reported && a.from == acc.Reporter && a.status == 1 {
			stood++
		}
	}
	require.Equal(t, 1, stood, "the accusation of the record is in the block it names, from the reporter it names")

	// the block which settles it (reported + the window): the accuser gets the bond and the reward back, less the gas of its transactions of that block
	require.Equal(t, acc.Reported+rulesWindow, acc.Due)
	waitForBlock(t, nodes, acc.Due+1)
	got := new(big.Int).Sub(balanceAt(t, nodes[0], acc.Reporter, acc.Due), balanceAt(t, nodes[0], acc.Reporter, acc.Due-1))
	got.Add(got, gasCostIn(t, nodes[0], acc.Due, acc.Reporter))
	require.Equal(t, big.NewInt(rulesReportBond+rulesReportAward), got, "the bond and the reward of a reporter, paid by the block which settles the accusation")
	// and it paid the bond when it accused (the other accusations of the block reverted and gave the coin back)
	paid := new(big.Int).Sub(balanceAt(t, nodes[0], acc.Reporter, acc.Reported-1), balanceAt(t, nodes[0], acc.Reporter, acc.Reported))
	paid.Sub(paid, gasCostIn(t, nodes[0], acc.Reported, acc.Reporter))
	require.Equal(t, big.NewInt(rulesReportBond), paid, "the bond left the account of the accuser with the accusation")
	// the pool of the term is the fees of its blocks less the reward it paid, and the bond of every accusation which was answered (an honest key
	// can be accused and answer: its accuser loses the bond to the pool); read at one head
	eventually(t, time.Minute, "the pool of the term 0 is the fees less the reward", func() error {
		h1 := mustBlock(t, nodes[0])
		var after struct {
			Pool *hexutil.Big `json:"pool"`
		}
		if err := nodes[0].client.Call(&after, "zbft_getRewardPool", 0); err != nil {
			return err
		}
		fees := feesOfBlocks(t, nodes[0], 1, h1)
		if h2 := mustBlock(t, nodes[0]); h1 != h2 {
			return fmt.Errorf("the head moved")
		}
		extra := new(big.Int).Sub(after.Pool.ToInt(), new(big.Int).Sub(fees, big.NewInt(rulesReportAward)))
		bond := big.NewInt(rulesReportBond)
		if extra.Sign() < 0 || new(big.Int).Mod(extra, bond).Sign() != 0 {
			return fmt.Errorf("the pool %s, the fees %s: the difference %s is no whole number of bonds", after.Pool.ToInt(), fees, extra)
		}
		return nil
	})
	requireReserve(t, nodes[0])

	// the node of the key could not answer: it logged it
	logs, err := os.ReadFile(filepath.Join(nodes[3].dir, "geth.log"))
	require.NoError(t, err)
	require.True(t, strings.Contains(string(logs), "The node can not answer an accusation of one of its keys"), "the node says it can not answer, at warning level")

	// the chain is whole: every node ran every block
	requireSameState(t, nodes, mustBlock(t, nodes[0])+2)
	requireReserve(t, nodes[1])
}

// The rules with honest nodes only: a hundred blocks, no key is guilty, no key is accused for good, and the account holds exactly what the
// notes, the pools and the bonds are owed (an accusation which was answered moved its bond into the pool of the term).
func TestZBFTStageBRulesDoNotPunishHonestKeysLive(t *testing.T) {
	tl := buildLiveTools(t)
	lc := startLiveStageBNetwork(t, tl, withRules(), withReportReward(rulesReportAward))
	nodes := lc.nw.nodes
	watchReserve(t, nodes[0])
	eventually(t, 5*time.Minute, "block 100", func() error {
		n, err := blockNumber(nodes[0].client)
		if err == nil && n < 100 {
			err = fmt.Errorf("at block %d", n)
		}
		return err
	})
	waitForBlock(t, nodes, 100)
	for i := range nodes {
		seal := crypto.PubkeyToAddress(lc.nodes[i].seal.PublicKey)
		for j, n := range nodes {
			var v liveVerdict
			require.NoError(t, n.client.Call(&v, "zbft_getVerdict", seal))
			require.False(t, v.Guilty, "the key of node %d is honest (asked of node %d)", i, j)
		}
	}
	// an accusation of an honest key (a message which the rules read as a fault until the key shows the messages that justify it) which
	// stood was answered: it is no longer open, and whatever bonds are held belong to accusations which are open now
	head := mustBlock(t, nodes[0])
	for _, a := range opsIn(t, nodes[0], 1, head, 0x16) {
		t.Logf("operation 0x16 at block %d from %s, status %d, value %s", a.block, a.from.Hex(), a.status, a.value)
	}
	requireReserve(t, nodes[0])
	requireSameState(t, nodes, head+2)
}
