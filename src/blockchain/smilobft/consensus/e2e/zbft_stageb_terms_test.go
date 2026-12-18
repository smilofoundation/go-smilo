//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"os/exec"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	smiloutils "go-smilo/src/blockchain/smilobft/cmd/smiloutils/src"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// Live tests of stage B which no other part runs (task 9, part 9d of #252, issue #276): a real partition, and a chain through three terms.

// cutPeers removes every peer between the two sides, on both ends, and waits until no node lists a node of the other side.
func cutPeers(t *testing.T, sides [][]*node) {
	t.Helper()
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			var removed bool
			require.NoError(t, a.client.Call(&removed, "admin_removePeer", enodeOf(b)))
			require.NoError(t, b.client.Call(&removed, "admin_removePeer", enodeOf(a)))
		}
	}
	for i, side := range sides {
		for _, n := range side {
			n := n
			eventually(t, 30*time.Second, fmt.Sprintf("node %s is cut from the other side", n.address.Hex()), func() error {
				var peers []struct{ ID string }
				if err := n.client.Call(&peers, "admin_peers"); err != nil {
					return err
				}
				for _, p := range peers {
					for _, other := range sides[1-i] {
						if p.ID == enode.PubkeyToIDV4(&other.key.PublicKey).String() {
							return fmt.Errorf("still a peer of %s", other.address.Hex())
						}
					}
				}
				return nil
			})
		}
	}
}

// TestZBFTStageBPartitionLive: the four validators of a stage B chain are cut in two halves of two (the quorum is three): no block on either
// side, and a real registration sent to each side stays in its pool (it is no block, so no leaf and no spent note); when the halves are
// connected again the chain goes on as one, both registrations are mined once, and every node has the same stage B state.
func TestZBFTStageBPartitionLive(t *testing.T) {
	tl := buildLiveTools(t)
	lc := startLiveStageBNetwork(t, tl)
	nodes := lc.nw.nodes
	run := newLiveRun(t, tl, lc)
	sides := [][]*node{nodes[:2], nodes[2:]}

	waitForBlock(t, nodes, 8)
	info := stageBOf(t, nodes[0], nil)
	gas := info.Gas
	closeBlock := uint64(info.Registration.CloseBlock)

	// one sender on each side, each one is the relayer of its proof (the same account with two nonces on two sides would be gapped)
	senders := []*node{lc.sender(t, 0, nodes[0]), lc.sender(t, 1, nodes[2])}
	chainFile := run.fetch(nodes[0])
	dataA, _ := run.register(chainFile, lc.nodes[0].seat.note, lc.nodes[0].next, 1, senders[0])
	dataB, _ := run.register(chainFile, lc.nodes[2].seat.note, lc.nodes[2].next, 1, senders[1])

	cutPeers(t, sides)
	time.Sleep(6 * time.Second) // what was in flight
	frozen := make([]uint64, len(nodes))
	for i, n := range nodes {
		frozen[i] = mustBlock(t, n)
	}
	before := make([]string, len(nodes))
	for i, n := range nodes {
		before[i] = fmt.Sprintf("%+v", stageBOf(t, n, nil))
	}

	hashA, err := submit(t, senders[0], nonceOf(t, senders[0]), big.NewInt(0), gas["register"], dataA)
	require.NoError(t, err, "the registration is accepted into the pool of the side A")
	hashB, err := submit(t, senders[1], nonceOf(t, senders[1]), big.NewInt(0), gas["register"], dataB)
	require.NoError(t, err, "the registration is accepted into the pool of the side B")

	time.Sleep(25 * time.Second)
	for i, n := range nodes {
		require.Equal(t, frozen[i], mustBlock(t, n), "node %d made a block in a half without the quorum", i)
		require.Equal(t, before[i], fmt.Sprintf("%+v", stageBOf(t, n, nil)), "the stage B state of node %d did not change: no block", i)
		var rec *liveReceipt
		require.NoError(t, n.client.Call(&rec, "eth_getTransactionReceipt", hashA), "node %d", i)
		require.Nil(t, rec, "the registration of the side A is in no block (node %d)", i)
		require.NoError(t, n.client.Call(&rec, "eth_getTransactionReceipt", hashB), "node %d", i)
		require.Nil(t, rec, "the registration of the side B is in no block (node %d)", i)
	}

	// connected again
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			var added bool
			require.NoError(t, a.client.Call(&added, "admin_addPeer", enodeOf(b)))
		}
	}
	// the transaction of each side is known to the nodes of the other side (in their pool, or in a block they imported)
	for _, c := range []struct {
		hash  common.Hash
		nodes []*node
	}{{hashA, sides[1]}, {hashB, sides[0]}} {
		for _, n := range c.nodes {
			n, hash := n, c.hash
			eventually(t, 2*time.Minute, "a transaction of the other half reaches the node", func() error {
				var tx map[string]interface{}
				if err := n.client.Call(&tx, "eth_getTransactionByHash", hash); err != nil {
					return err
				}
				if tx == nil {
					return fmt.Errorf("node %s does not know %s yet", n.address.Hex(), hash.Hex())
				}
				return nil
			})
		}
	}
	top := frozen[0]
	for _, f := range frozen {
		if f > top {
			top = f
		}
	}
	waitForBlockWithin(t, nodes, top+10, 5*time.Minute)
	// the pool of a side is announced to the peers of the other when they connect: if the registrations are not mined, the nodes did not
	// exchange them (this test does not send them again)
	var leaves []common.Hash
	for _, h := range []common.Hash{hashA, hashB} {
		var rec *liveReceipt
		eventually(t, 3*time.Minute, "a registration of a side is mined after the heal", func() error {
			rec = nil
			if err := nodes[0].client.Call(&rec, "eth_getTransactionReceipt", h); err != nil {
				return err
			}
			if rec == nil {
				return fmt.Errorf("not mined (head %d): the pools of the two sides were not exchanged", mustBlock(t, nodes[0]))
			}
			return nil
		})
		require.Equal(t, uint64(1), uint64(rec.Status), "the registration is mined with status 1")
		require.Len(t, rec.leavesOf(t), 1)
		leaves = append(leaves, rec.leavesOf(t)[0])
	}
	require.Equal(t, common.BytesToHash(dataA[33:65]), leaves[0], "the new commitment of the side A")
	require.Equal(t, common.BytesToHash(dataB[33:65]), leaves[1], "the new commitment of the side B")
	require.Less(t, top, closeBlock, "the registrations are inside the window")

	head := mustBlock(t, nodes[0])
	requireSameState(t, nodes, head)
	waitForBlockWithin(t, nodes, head+5, 3*time.Minute) // the chain goes on after the state is the same
	require.Equal(t, uint64(liveGenesisSeat+2), uint64(stageBOf(t, nodes[1], nil).NoteCount), "the two new notes are in the tree of every node")
}

// committeeSeals are the members of the committee which the node holds for the epoch of a block.
func committeeSeals(t *testing.T, n *node, at uint64) []common.Address {
	t.Helper()
	var c struct {
		Members []struct{ Address common.Address }
	}
	require.NoError(t, n.client.Call(&c, "zbft_getCommittee", hexutil.EncodeUint64(at)))
	out := make([]common.Address, len(c.Members))
	for i, m := range c.Members {
		out[i] = m.Address
	}
	return out
}

func containsSeal(list []common.Address, a common.Address) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}

// tryWallet runs the wallet and returns its output and error (the tests which want it to refuse).
func (tl *liveTools) tryWallet(args ...string) (string, error) {
	out, err := exec.Command(tl.wallet, args...).CombinedOutput()
	return string(out), err
}

// callError is what the node answers to a call of the staking account with the input, as the sender, on the head: "" when the call succeeds.
func callError(t *testing.T, n *node, from common.Address, input []byte) string {
	t.Helper()
	var out hexutil.Bytes
	err := n.client.Call(&out, "eth_call", map[string]interface{}{"from": from, "to": params.ZBFTStakingAddress, "data": hexutil.Bytes(input), "gas": "0xf4240"}, "latest")
	if err == nil {
		return ""
	}
	return err.Error()
}

// roleKeys: the five registrants of every term of TestZBFTStageBTermsLive.
const (
	roleN0 = iota
	roleN1
	roleN2
	roleFifth
	roleN3
)

func termStart(term uint64) uint64 { return term*liveTermLength + 1 }

// TestZBFTStageBTermsLive runs a chain of stage B through three terms with a byzantine node and real proofs, and reads what no shorter test
// can: the rotation of the term 2 and of the term 3, the second and third verdict lists, the committee after a guilty key is dropped, the
// evidence which arrives late (inside the window of its term but too old, and after the settlement), the refusal of a registration before the
// list of the term before is out, and a note which skipped the terms 2 and 3 and then registers for the term 4: its proof applies the verdicts
// of two keys which are two and three terms old. The chain has five registered keys in each term (the rotation needs two thirds of the seven
// seats): the keys of the nodes 0 to 3 and a fifth key of no node, which never signs.
//
//	term 1: nodes 0, 1 and 3 by their genesis seats, node 2 by a seat with no key, the fifth by another; the genesis seat of the node 2 never registers
//	terms 2 and 3: the same notes again (the seat of the node 3 is replaced by the spare which has no key) with the keys of the term
//	the seat of the node 3 holds the keys of the terms 0 and 1, both guilty: it skips the terms 2 and 3 and registers for the term 4
func TestZBFTStageBTermsLive(t *testing.T) {
	tl := buildLiveTools(t)
	const reportReward = 1_000_000_000_000_000
	lc := startLiveStageBNetwork(t, tl, withByzantineNode(3, 30), withReportReward(reportReward))
	run := newLiveRun(t, tl, lc)
	nodes := lc.nw.nodes
	watchReserve(t, nodes[0])
	acct := lc.sender(t, 0, nodes[0])
	fee, price := big.NewInt(liveRelayFee), big.NewInt(liveGasPrice)
	seatBig := big.NewInt(seatSize)
	slashBps, _, _, _ := (&params.ZBFTConfig{}).Slashing()
	started := time.Now()

	// every wait is at 3 seconds a block and 4 minutes more: one in five proposers is the fifth key, which does not sign
	waitTo := func(height uint64) {
		t.Helper()
		head := mustBlock(t, nodes[0])
		budget := 4 * time.Minute
		if height > head {
			budget += time.Duration(height-head) * 3 * time.Second
		}
		waitForBlockWithin(t, nodes, height, budget)
	}
	keyOf := func(role int, term uint64) *smiloutils.StageBKeyFile {
		switch role {
		case roleN0, roleN1, roleN2, roleN3:
			n := lc.nodes[map[int]int{roleN0: 0, roleN1: 1, roleN2: 2, roleN3: 3}[role]]
			switch term {
			case 0:
				return n.key0
			case 1:
				return n.next
			}
			return n.later[term]
		}
		switch term {
		case 1:
			return lc.fifth
		}
		return lc.fifthLater[term]
	}

	waitForBlock(t, nodes, 4)
	info := stageBOf(t, nodes[0], nil)
	gas := info.Gas
	for i := 0; i < 3; i++ { // the pool of the term 0 (the reward of the reporter is paid from it)
		sendAndWaitStatus(t, nodes, 0, map[string]interface{}{
			"from": acct.address, "to": nodes[0].address, "value": "0x1", "gas": "0x5208", "gasPrice": "0x174876e800",
		}, 1)
	}

	type regIn struct {
		role int
		note string
	}
	// registerAll makes the registrations of a term from one read of the chain and returns them with the new note of each role
	registerAll := func(term uint64, ins []regIn) (regs []liveReg, notes map[int]string) {
		t.Helper()
		chainFile := run.fetch(nodes[2])
		notes = map[int]string{}
		for _, in := range ins {
			data, note := run.register(chainFile, in.note, keyOf(in.role, term), term, acct)
			regs = append(regs, liveReg{data: data})
			notes[in.role] = note
		}
		return regs, notes
	}
	held := map[int]string{}
	var skipper string

	// ---- the term 1: five registrations; the seat of the node 3 registers its next key, so that it holds the keys of the terms 0 and 1
	regs1, notes1 := registerAll(1, []regIn{{roleN0, lc.nodes[0].seat.note}, {roleN1, lc.nodes[1].seat.note}, {roleN3, lc.nodes[3].seat.note},
		{roleN2, lc.spares[0].note}, {roleFifth, lc.spares[1].note}})
	last, _ := run.sendAll(nodes, acct, gas["register"], regs1)
	require.Less(t, last, uint64(info.Registration.CloseBlock), "the registrations are inside the window")
	skipper = notes1[roleN3]
	for _, r := range []int{roleN0, roleN1, roleN2, roleFifth} {
		held[r] = notes1[r]
	}
	held[roleN3] = lc.spares[2].note // the spare which has no key registers the keys of the node 3 in the terms 2 and 3

	// ---- the wallet refuses a note which holds two keys without a verdict: the list of the term 0 is not out, the keys of the terms 0 and 1 are
	// both unjudged (the circuit asserts it: a unit test; here the wallet shows it through a running chain)
	two, err := tl.tryWallet("register", "-chain", run.fetch(nodes[2]), "-keys", tl.keys, "-note", skipper, "-key", tl.writeKey(t, "k.json", lc.extra[0]),
		"-term", "2", "-relayer", acct.address.Hex(), "-note-out", tl.path("x.json"), "-out", tl.path("x.hex"))
	require.Error(t, err, "a note with two keys without a verdict cannot register: %s", two)
	require.Contains(t, two, "two keys of the note have no verdict yet")

	// ---- the key of the node 3 is reported (the node signs two prevotes from the block 30) and the chain marks it guilty
	for i, n := range nodes {
		eventually(t, 8*time.Minute, fmt.Sprintf("the key of the node 3 of the term 0 is guilty on node %d", i), func() error {
			if !isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[3].seal.PublicKey)) {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
	}

	// what the reporter of the term 0 was paid (the state of an old block is not kept: read now)
	head0 := mustBlock(t, nodes[0])
	reports0 := reportsIn(t, nodes[0], 30, head0)
	paid0 := paidOf(reports0)
	require.Len(t, paid0, 1, "one paid report for the key of the term 0")
	require.Less(t, head0-paid0[0].block, uint64(100), "the state of the block of the report is still kept")
	payout0 := payoutOf(t, nodes[0], paid0[0], reports0)
	require.Equal(t, big.NewInt(reportReward), payout0, "the pool of the term 0 holds the reward of the reporter")

	// ---- the list of the term 0 is out (block 251): registrations for the term 2 by the five notes; the node 3 has the spare
	waitJudged(t, nodes, 1, 12*time.Minute)
	recs0 := recordsOf(t, nodes, 0)
	require.Len(t, recs0, liveKeyedSeats, "one record for each key of the term 0")
	require.Equal(t, 1, mustJudged(t, nodes[0]))
	for i, n := range nodes {
		eventually(t, 5*time.Minute, fmt.Sprintf("the key of the term 1 of the node 3 is guilty on node %d", i), func() error {
			if !isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[3].nextSeal.PublicKey)) {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
	}
	head1 := mustBlock(t, nodes[0])
	reports1 := reportsIn(t, nodes[0], termStart(1), head1)
	paid1 := paidOf(reports1)
	require.Len(t, paid1, 1, "the key of the term 1 of the node 3 is reported once in its term (the other reports revert)")
	stored1 := paid1[0]
	require.Less(t, head1-stored1.block, uint64(100), "the state of the block of the report is still kept")
	payout1 := payoutOf(t, nodes[0], stored1, reports1)
	// the proof of the skipper for the term 3 at JudgedCount 1: made now (one key judged, the key of the term 1 not), sent at the block 481
	earlyChain := run.fetch(nodes[2])
	earlyData, _ := run.register(earlyChain, skipper, lc.extra[0], 3, acct)
	regs2, notes2 := registerAll(2, []regIn{{roleN0, held[roleN0]}, {roleN1, held[roleN1]}, {roleN2, held[roleN2]}, {roleFifth, held[roleFifth]}, {roleN3, held[roleN3]}})
	last2, _ := run.sendAll(nodes, acct, gas["register"], regs2)
	require.Less(t, last2, termStart(2)-60, "the registrations for the term 2 are inside the window (it closes 60 blocks before the term)")
	for r, n := range notes2 {
		held[r] = n
	}

	// ---- the term 2 starts at the block 481: the rotation is accepted with the five keys; the committee of the first epoch has the five
	waitTo(termStart(2) + 2)
	for i, n := range nodes {
		var rot rotationInfo
		require.NoError(t, n.client.Call(&rot, "zbft_getRotation", 2), "node %d", i)
		require.Equal(t, rotationInfo{State: "accepted", Keys: 5, Named: 0}, rot, "node %d", i)
	}
	// the skipper registers for the term 3 before the list of the term 1 is out (it closes at the block 490): refused by the ledger, with a
	// proof which is valid (one key without a verdict): the line is `JudgedCount + 1 < term`
	headEarly := mustBlock(t, nodes[0]) // read before the submit: a slow call must not make the host look slow
	_, err = submit(t, acct, nonceOf(t, acct), big.NewInt(0), gas["register"], earlyData)
	require.LessOrEqual(t, headEarly, termStart(2)+9, "the host was too slow: the list of the term 1 is out at the block 491 (head %d)", headEarly)
	require.Error(t, err, "a registration for the term 3 before the list of the term 1 is out (head %d)", headEarly)
	require.Contains(t, err.Error(), "not out yet")

	// ---- late evidence, first copy: the stored report of the key of the term 1, sent while the key is still registered (the term 1 is not
	// settled before the block 491) and when its statement is older than the unbonding period: mined with status 0, pays nothing, the key
	// stays guilty. The call answers `execution reverted`: the reason of the refusal is not in the answer (see the limits in the docs)
	reason := callError(t, nodes[0], acct.address, stored1.input)
	require.Contains(t, reason, "reverted", "the call of a report which is too old fails")
	h, err := submit(t, acct, nonceOf(t, acct), big.NewInt(0), 1_000_000, stored1.input)
	require.NoError(t, err)
	late := mined(t, nodes, h, 0)
	lateBlock := late.BlockNumber.ToInt().Uint64()
	require.LessOrEqual(t, lateBlock, termStart(2)+9, "the first late copy is mined while the key of the term 1 is still registered (the settlement starts at the block 491)")
	require.Greater(t, lateBlock, stored1.block+uint64(zbftUnbondingPeriod), "its statement is older than the unbonding period")
	require.Equal(t, new(big.Int).Mul(new(big.Int).SetUint64(uint64(late.GasUsed)), price),
		new(big.Int).Sub(balanceAt(t, nodes[0], acct.address, lateBlock-1), balanceAt(t, nodes[0], acct.address, lateBlock)),
		"a late report costs its gas and pays nothing")
	require.True(t, isGuilty(t, nodes[1], crypto.PubkeyToAddress(lc.nodes[3].nextSeal.PublicKey)), "the key is guilty still")

	for i, n := range nodes {
		eventually(t, 5*time.Minute, fmt.Sprintf("the key of the term 2 of the node 3 is guilty on node %d", i), func() error {
			if !isGuilty(t, n, lc.nodes[3].later[2].Seal) {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
	}
	reports2e := reportsIn(t, nodes[0], termStart(2), mustBlock(t, nodes[0]))
	paid2e := paidOf(reports2e)
	require.Len(t, paid2e, 1)
	require.Less(t, mustBlock(t, nodes[0])-paid2e[0].block, uint64(100), "the state of the block of the report is still kept")
	payout2 := payoutOf(t, nodes[0], paid2e[0], reports2e)

	// ---- the list of the term 1 (block 491): the second verdict list
	waitJudged(t, nodes, 2, 12*time.Minute)
	recs1 := recordsOf(t, nodes, 1)
	require.Len(t, recs1, 5, "one record for each of the five keys of the term 1")
	var unit1 *big.Int
	for role, name := range map[int]string{roleN0: "node 0", roleN1: "node 1", roleN2: "node 2"} {
		rec, ok := recs1[keyOf(role, 1).KeyHash]
		require.True(t, ok, "the record of the key of the %s in the term 1", name)
		requireRate(t, name+": an honest key", rec.Rate, 0)
		require.Equal(t, 1, rec.Reward.Sign(), "%s has a reward", name)
		if unit1 == nil {
			unit1 = rec.Reward
		}
		require.Equal(t, unit1, rec.Reward)
	}
	g1 := recs1[keyOf(roleN3, 1).KeyHash]
	requireRate(t, "the key of the term 1 of the node 3: guilty", g1.Rate, slashBps)
	require.Zero(t, g1.Reward.Sign())
	f1 := recs1[keyOf(roleFifth, 1).KeyHash]
	require.Zero(t, f1.Reward.Sign(), "the fifth key never signs: no reward")
	t.Logf("term 1: unit %s, guilty rate %d, fifth rate %d", unit1, g1.Rate, f1.Rate)

	// the committee: the first epoch of the term 1 has the five keys; after the report of the guilt the committee of the next epoch drops the
	// guilty key and has the four others (the chain goes on with three of four)
	g1Block := stored1.block
	before := committeeSeals(t, nodes[0], termStart(1)+1)
	require.Len(t, before, 5)
	require.True(t, containsSeal(before, crypto.PubkeyToAddress(lc.nodes[3].nextSeal.PublicKey)))
	afterAt := (g1Block/zbftEpochPeriod+2)*zbftEpochPeriod + 1
	require.Less(t, afterAt, termStart(2))
	after := committeeSeals(t, nodes[0], afterAt)
	require.Len(t, after, 4, "the committee after the guilty key is dropped (block %d, the report was in the block %d)", afterAt, g1Block)
	require.False(t, containsSeal(after, crypto.PubkeyToAddress(lc.nodes[3].nextSeal.PublicKey)))
	require.True(t, containsSeal(after, lc.fifth.Seal), "the fifth is still a member")

	// ---- a report of the same evidence after the settlement of the term 1: the key is erased, nothing is paid, the list does not change
	h, err = submit(t, acct, nonceOf(t, acct), big.NewInt(0), 1_000_000, stored1.input)
	require.NoError(t, err)
	lateAfter := mined(t, nodes, h, 0)
	lb := lateAfter.BlockNumber.ToInt().Uint64()
	require.Equal(t, new(big.Int).Mul(new(big.Int).SetUint64(uint64(lateAfter.GasUsed)), price),
		new(big.Int).Sub(balanceAt(t, nodes[0], acct.address, lb-1), balanceAt(t, nodes[0], acct.address, lb)), "a report after the settlement costs its gas and pays nothing")
	require.Contains(t, callError(t, nodes[0], acct.address, stored1.input), "reverted", "after the settlement the call fails")
	require.Equal(t, fmt.Sprint(recs1), fmt.Sprint(recordsOf(t, nodes, 1)), "the list of the term 1 does not change")

	// ---- the unit of the terms 0 and 1 against the pools the receipts say: the fees of the blocks of the term, plus what the term before left
	// (its pool less what its keys took), less what the reporter was paid
	pool0 := new(big.Int).Sub(feesOfBlocks(t, nodes[0], 1, liveTermLength), payout0)
	var unit0 *big.Int
	for r := roleN0; r <= roleN2; r++ {
		rec := recs0[keyOf(r, 0).KeyHash]
		requireRate(t, "an honest key of the term 0", rec.Rate, 0)
		require.Equal(t, 1, rec.Reward.Sign(), "an honest key of the term 0 has a reward")
		if unit0 == nil {
			unit0 = rec.Reward
		}
		require.Equal(t, unit0, rec.Reward, "every active key of the term 0 has the same reward")
	}
	requireUnit(t, unit0, pool0, 3, 4)
	rest0 := new(big.Int).Sub(pool0, new(big.Int).Mul(unit0, big.NewInt(3)))
	pool1 := new(big.Int).Add(feesOfBlocks(t, nodes[0], termStart(1), termStart(2)-1), rest0)
	pool1.Sub(pool1, payout1)
	requireUnit(t, unit1, pool1, 3, 4)

	// ---- the registrations for the term 3 (the window opens when the list of the term 1 is out)
	regs3, notes3 := registerAll(3, []regIn{{roleN0, held[roleN0]}, {roleN1, held[roleN1]}, {roleN2, held[roleN2]}, {roleFifth, held[roleFifth]}, {roleN3, held[roleN3]}})
	last3, _ := run.sendAll(nodes, acct, gas["register"], regs3)
	require.Less(t, last3, termStart(3)-60, "the registrations for the term 3 are inside the window")
	for r, n := range notes3 {
		held[r] = n
	}

	// ---- the term 3: the rotation is accepted again with five keys; the list of the term 2 (block 731) is the third; the committee of the term
	// 2 dropped the guilty key of its own term too
	waitTo(termStart(3) + 2)
	for i, n := range nodes {
		var rot rotationInfo
		require.NoError(t, n.client.Call(&rot, "zbft_getRotation", 3), "node %d", i)
		require.Equal(t, rotationInfo{State: "accepted", Keys: 5, Named: 0}, rot, "node %d", i)
	}
	reports2 := reportsIn(t, nodes[0], termStart(2), termStart(3)-1)
	paid2 := paidOf(reports2)
	require.Len(t, paid2, 1, "the key of the term 2 of the node 3 is reported once in its term")
	g2Block := paid2[0].block
	guilty2 := lc.nodes[3].later[2].Seal
	require.True(t, isGuilty(t, nodes[1], guilty2), "the key of the term 2 of the node 3 is guilty")
	require.Len(t, committeeSeals(t, nodes[0], termStart(2)+1), 5)
	after2At := (g2Block/zbftEpochPeriod+2)*zbftEpochPeriod + 1
	require.Less(t, after2At, termStart(3))
	after2 := committeeSeals(t, nodes[0], after2At)
	require.Len(t, after2, 4, "the committee of the term 2 after the guilty key is dropped (block %d, the report was in the block %d)", after2At, g2Block)
	require.False(t, containsSeal(after2, guilty2))
	require.True(t, containsSeal(after2, lc.fifthLater[2].Seal))

	waitJudged(t, nodes, 3, 15*time.Minute)
	recs2 := recordsOf(t, nodes, 2)
	require.Len(t, recs2, 5)
	unit2 := recs2[keyOf(roleN0, 2).KeyHash].Reward
	for r := roleN0; r <= roleN2; r++ {
		rec := recs2[keyOf(r, 2).KeyHash]
		requireRate(t, "an honest key of the term 2", rec.Rate, 0)
		require.Equal(t, unit2, rec.Reward)
	}
	require.Equal(t, 1, unit2.Sign())
	g2 := recs2[keyOf(roleN3, 2).KeyHash]
	requireRate(t, "the key of the term 2 of the node 3: guilty", g2.Rate, slashBps)
	require.Zero(t, g2.Reward.Sign())
	require.Zero(t, recs2[keyOf(roleFifth, 2).KeyHash].Reward.Sign())
	rest1 := new(big.Int).Sub(pool1, new(big.Int).Mul(unit1, big.NewInt(3)))
	pool2 := new(big.Int).Add(feesOfBlocks(t, nodes[0], termStart(2), termStart(3)-1), rest1)
	pool2.Sub(pool2, payout2)
	requireUnit(t, unit2, pool2, 3, 4)

	// ---- the skipper: its note holds the keys of the terms 0 and 1, both guilty, and it did not register in the terms 2 and 3. It registers
	// for the term 4 (the window is open: the list of the term 2 is out): the proof applies the verdicts of two keys which are older than the
	// two last terms. The wallet reads the records of all the terms from the nodes.
	require.Equal(t, uint64(3), uint64(stageBOf(t, nodes[0], nil).JudgedCount))
	r0, r1 := recs0[lc.nodes[3].key0.KeyHash], recs1[lc.nodes[3].next.KeyHash]
	requireRate(t, "the key of the term 0 of the node 3: guilty", r0.Rate, slashBps)
	require.Zero(t, r0.Reward.Sign(), "a guilty key has no reward")
	require.Zero(t, r1.Reward.Sign(), "a guilty key has no reward")
	requireRate(t, "the key of the term 1 of the node 3: guilty", r1.Rate, slashBps)
	skipData, skipNote := run.register(run.fetch(nodes[2]), skipper, lc.extra[1], 4, acct)
	want := noteBal(t, skipper) // the seat less the fee of its registration for the term 1 (a registration pays the fee from the note)
	require.Equal(t, new(big.Int).Sub(seatBig, fee), want)
	for _, rec := range []struct {
		Reward *big.Int
		Rate   uint64
	}{r0, r1} {
		want.Sub(want, penaltyOf(want, rec.Rate))
		want.Add(want, rec.Reward)
	}
	want.Sub(want, fee)
	require.Equal(t, want, noteBal(t, skipNote), "the new note of the skipper: the seat after the verdict of the term 0 and then the verdict of the term 1, less the fee")
	require.Equal(t, -1, want.Cmp(new(big.Int).Sub(seatBig, fee)), "both verdicts took coin")
	relBefore := balanceAt(t, nodes[0], acct.address, mustBlock(t, nodes[0]))
	hs, err := submit(t, acct, nonceOf(t, acct), big.NewInt(0), gas["register"], skipData)
	require.NoError(t, err)
	rs := mined(t, nodes, hs, 1)
	bn := rs.BlockNumber.ToInt().Uint64()
	require.Len(t, rs.leavesOf(t), 1)
	require.Equal(t, common.BytesToHash(skipData[33:65]), rs.leavesOf(t)[0], "the leaf of the registration is the new commitment the wallet made")
	require.Equal(t, new(big.Int).Sub(fee, new(big.Int).Mul(new(big.Int).SetUint64(uint64(rs.GasUsed)), price)),
		new(big.Int).Sub(balanceAt(t, nodes[0], acct.address, bn), relBefore), "the relayer: the relay fee less the gas")
	_, err = submit(t, acct, nonceOf(t, acct), big.NewInt(0), gas["register"], skipData)
	require.Error(t, err)
	require.Contains(t, err.Error(), "the nullifier is spent")
	require.Less(t, bn, termStart(4)-60)

	tail := mustBlock(t, nodes[0]) + 2
	requireSameState(t, nodes, tail)
	requireReserve(t, nodes[0])
	t.Logf("the run took %s; units %s %s %s; guilty rates %d %d %d", time.Since(started).Round(time.Second), unit0, unit1, unit2, recs0[lc.nodes[3].key0.KeyHash].Rate, g1.Rate, g2.Rate)
}

// paidOf are the reports of a list with status 1.
func paidOf(reports []liveReport) []liveReport {
	var out []liveReport
	for _, rp := range reports {
		if rp.status == 1 {
			out = append(out, rp)
		}
	}
	return out
}

// payoutOf is what the reporter of a paid report was paid: the rise of its balance in the block plus the gas of every report it sent in it.
func payoutOf(t *testing.T, n *node, rp liveReport, reports []liveReport) *big.Int {
	t.Helper()
	delta := new(big.Int).Sub(balanceAt(t, n, rp.from, rp.block), balanceAt(t, n, rp.from, rp.block-1))
	for _, other := range reports {
		if other.from == rp.from && other.block == rp.block {
			delta.Add(delta, new(big.Int).Mul(new(big.Int).SetUint64(other.gas), other.price))
		}
	}
	return delta
}

func mustJudged(t *testing.T, n *node) int {
	return int(stageBOf(t, n, nil).JudgedCount)
}
