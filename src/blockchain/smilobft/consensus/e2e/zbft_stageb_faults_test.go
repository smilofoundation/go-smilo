//go:build linux
// +build linux

package e2e

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	smiloutils "go-smilo/src/blockchain/smilobft/cmd/smiloutils/src"
	"go-smilo/src/blockchain/smilobft/params"
)

// Faults of stage B on running nodes with real proofs (task 9, part 9b of #252): a key which signs two prevotes of a round (reported by the
// nodes with the operation 0x15, written into the verdict list, paid by the seat which held the key) and a key which is silent (judged
// silent by the activity proofs, its penalty carried into a registration proof of the wallet). The numbers asserted come from the verdict
// records the nodes hold (a missed reveal of the beacon adds `slash-reveal-bps` to the rate of a key, so a rate is not a constant of the
// test): the test reads the record of each key and computes what each seat must hold from it, independently of the wallet.

// liveRun has what the tests of the live chains share.
type liveRun struct {
	t     *testing.T
	tl    *liveTools
	lc    *liveChain
	chain *big.Int
}

func newLiveRun(t *testing.T, tl *liveTools, lc *liveChain) *liveRun {
	return &liveRun{t: t, tl: tl, lc: lc, chain: big.NewInt(chainID)}
}

// fetch is the wallet reading the chain through the RPC of a node (one read; every proof of the test names a root of the ring).
func (r *liveRun) fetch(from *node) string {
	out := r.tl.path("chain.json")
	r.tl.runWallet(r.t, "fetch", "-rpc", rpcURL(from), "-out", out)
	return out
}

func nonceOf(t *testing.T, n *node) uint64 {
	t.Helper()
	var c hexutil.Uint64
	require.NoError(t, n.client.Call(&c, "eth_getTransactionCount", n.address, "pending"))
	return uint64(c)
}

// register makes the registration of a seat note for a term with the wallet, and returns the calldata of the transaction and the new note.
func (r *liveRun) register(chainFile, note string, key *smiloutils.StageBKeyFile, term uint64, sender *node) ([]byte, string) {
	t := r.t
	keyFile := r.tl.writeKey(t, "next.json", key)
	prepared, noteOut := r.tl.path("prepared.json"), r.tl.path("seat-new.json")
	r.tl.runWallet(t, "register", "-chain", chainFile, "-keys", r.tl.keys, "-note", note, "-key", keyFile, "-term", fmt.Sprint(term),
		"-relayer", sender.address.Hex(), "-note-out", noteOut, "-out", prepared)
	var prep smiloutils.PreparedRegister
	raw, err := os.ReadFile(prepared)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &prep))
	data, err := smiloutils.RegisterCalldata(key, r.chain, &prep)
	require.NoError(t, err)
	return data, noteOut
}

// registrations makes the five registrations for the term 1 from one read: the next keys of the nodes 0 and 1 by their own seats, the next
// key of the node 2 and the next key of the node 3 and a key of no node by the three seats with no key. The seats of the nodes 2 and 3 do not
// register: they are the seats which exit or register for the term 2 when the verdicts are out.
func (r *liveRun) registrations(chainFile string, sender *node) (regs []liveReg) {
	lc := r.lc
	regs = []liveReg{
		{seat: lc.nodes[0].seat, key: lc.nodes[0].next},
		{seat: lc.nodes[1].seat, key: lc.nodes[1].next},
		{seat: lc.spares[0], key: lc.nodes[2].next},
		{seat: lc.spares[1], key: lc.nodes[3].next},
		{seat: lc.spares[2], key: lc.fifth},
	}
	for i := range regs {
		regs[i].data, _ = r.register(chainFile, regs[i].seat.note, regs[i].key, 1, sender)
	}
	return regs
}

type liveReg struct {
	seat liveSeat
	key  *smiloutils.StageBKeyFile
	data []byte
}

// sendAll submits the registrations in order from one account and waits for them on `nodes`; it returns the last block and the gas used.
func (r *liveRun) sendAll(nodes []*node, sender *node, gas hexutil.Uint64, regs []liveReg) (last, gasUsed uint64) {
	t := r.t
	nonce := nonceOf(t, sender)
	var hashes []common.Hash
	for i, rg := range regs {
		h, err := submit(t, sender, nonce+uint64(i), big.NewInt(0), gas, rg.data)
		require.NoError(t, err, "registration %d", i)
		hashes = append(hashes, h)
	}
	for i, h := range hashes {
		rec := mined(t, nodes, h, 1)
		require.Len(t, rec.leavesOf(t), 1, "registration %d appends one leaf", i)
		require.Equal(t, common.BytesToHash(regs[i].data[33:65]), rec.leavesOf(t)[0], "the leaf of registration %d is the new commitment the wallet made", i)
		gasUsed += uint64(rec.GasUsed)
		if n := rec.BlockNumber.ToInt().Uint64(); n > last {
			last = n
		}
	}
	return last, gasUsed
}

// waitJudged waits until every node has the verdict list of `count` terms (the wallet reads one node: a node a block behind would give it a
// count which is too low).
func waitJudged(t *testing.T, nodes []*node, count uint64, within time.Duration) {
	t.Helper()
	for i, n := range nodes {
		eventually(t, within, fmt.Sprintf("the verdict lists of %d terms on node %d", count, i), func() error {
			if got := uint64(stageBOf(t, n, nil).JudgedCount); got < count {
				return fmt.Errorf("judged count %d", got)
			}
			return nil
		})
	}
}

// recordsOf reads the verdict list of a term from a node, which must have it closed, and checks that every node gives the same one.
func recordsOf(t *testing.T, nodes []*node, term uint64) map[common.Hash]struct {
	Reward *big.Int
	Rate   uint64
} {
	t.Helper()
	type page struct {
		Count       hexutil.Uint64 `json:"count"`
		Complete    bool           `json:"complete"`
		Root        *common.Hash   `json:"root"`
		VerdictAcc  common.Hash    `json:"verdictAcc"`
		JudgedCount hexutil.Uint64 `json:"judgedCount"`
		Term        hexutil.Uint64 `json:"term"`
		Records     []struct {
			KeyHash common.Hash  `json:"keyHash"`
			Reward  *hexutil.Big `json:"reward"`
			Rate    hexutil.Uint64
		} `json:"records"`
	}
	out := map[common.Hash]struct {
		Reward *big.Int
		Rate   uint64
	}{}
	var first string
	for i, n := range nodes {
		var p page
		require.NoError(t, n.client.Call(&p, "zbft_getVerdictRecords", term, 0, 256))
		require.True(t, p.Complete, "the list of the term %d is closed on node %d", term, i)
		require.Equal(t, int(p.Count), len(p.Records))
		require.NotNil(t, p.Root, "a closed list has its root")
		require.GreaterOrEqual(t, uint64(p.JudgedCount), term+1)
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		if i == 0 {
			first = string(raw)
			for _, rec := range p.Records {
				out[rec.KeyHash] = struct {
					Reward *big.Int
					Rate   uint64
				}{rec.Reward.ToInt(), uint64(rec.Rate)}
			}
		}
		require.JSONEq(t, first, string(raw), "node %d has the list of node 0", i)
	}
	return out
}

// noteBal is the balance of a seat note of the wallet.
func noteBal(t *testing.T, file string) *big.Int {
	t.Helper()
	var nf struct {
		Seat *struct{ Bal string }
	}
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &nf))
	require.NotNil(t, nf.Seat, "%s holds a seat note", file)
	v, ok := new(big.Int).SetString(nf.Seat.Bal, 10)
	require.True(t, ok, "balance %q", nf.Seat.Bal)
	return v
}

// noteValue is the value of a value note of the wallet.
func noteValue(t *testing.T, file string) *big.Int {
	t.Helper()
	var nf struct {
		Value *struct{ Value string }
	}
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &nf))
	require.NotNil(t, nf.Value, "%s holds a value note", file)
	v, ok := new(big.Int).SetString(nf.Value.Value, 10)
	require.True(t, ok)
	return v
}

// penaltyOf is what a seat note pays for a verdict: floor(balance * rate / 10000), taken on the balance before the reward is added.
func penaltyOf(bal *big.Int, rate uint64) *big.Int {
	p := new(big.Int).Mul(bal, new(big.Int).SetUint64(rate))
	return p.Quo(p, big.NewInt(10000))
}

// requireReserve: the account of the stage holds the shielded coin, the pools and the bonds of the open accusations, and nothing else (the penalised coin stays in the shielded
// counter, locked for ever; the reward of a term moves from its pool to the counter when the settlement starts). Read at one head: the
// balance and the counters are of the same block, the pools are read at the head, so the reading is repeated until the head did not move.
func requireReserve(t *testing.T, n *node) {
	t.Helper()
	eventually(t, time.Minute, "the reserved account holds the shielded coin and the pools", func() error {
		h1, err := blockNumber(n.client)
		if err != nil {
			return err
		}
		have := balanceAt(t, n, params.ZBFTStakingAddress, h1)
		at := stageBOf(t, n, hexutil.EncodeUint64(h1))
		want := new(big.Int).Set(at.Shielded.ToInt())
		if at.Rules != nil {
			want.Add(want, at.Rules.Bonds.ToInt()) // the bonds of the accusations which wait for their answer
		}
		term := uint64(at.Term)
		for k := uint64(0); k <= term+2; k++ {
			var pool struct {
				Pool *hexutil.Big `json:"pool"`
			}
			if err := n.client.Call(&pool, "zbft_getRewardPool", k); err != nil {
				return err
			}
			want.Add(want, pool.Pool.ToInt())
		}
		h2, err := blockNumber(n.client)
		if err != nil {
			return err
		}
		if h1 != h2 {
			return fmt.Errorf("the head moved")
		}
		if have.Cmp(want) != 0 {
			return fmt.Errorf("the account holds %s, the counters say %s (block %d)", have, want, h1)
		}
		return nil
	})
}

// reserveWatch reads the reserve of the staking account (`zbft_getStageBReserve`: the balance, the notes, the pools and the bonds of ONE block)
// at every block of the run, from the one it starts at, and fails the test at the end if the account held less than it owes at any of them
// (`whole`), or, in a run where nobody gives the account a coin by SELFDESTRUCT, if it held anything but what it owes (`exact`: the balance is
// the notes, the pools and the bonds, and the counter of the pools is the sum of the pools). The check at the end of a test (requireReserve) sees
// one block; this sees all of them, so a block in which a payout, a settlement or a bond is wrong and the next one hides it is found.
type reserveWatch struct {
	t       *testing.T
	n       *node
	stop    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	checked uint64
	bad     []string
}

type reserveRead struct {
	Number   hexutil.Uint64 `json:"blockNumber"`
	Held     *hexutil.Big   `json:"held"`
	Shielded *hexutil.Big   `json:"shielded"`
	Pools    *hexutil.Big   `json:"pools"`
	Rewards  *hexutil.Big   `json:"rewards"`
	Bonds    *hexutil.Big   `json:"bonds"`
	Whole    bool           `json:"whole"`
	Exact    bool           `json:"exact"`
}

func watchReserve(t *testing.T, n *node) *reserveWatch {
	t.Helper()
	w := &reserveWatch{t: t, n: n, stop: make(chan struct{}), done: make(chan struct{})}
	var next uint64
	eventually(t, 2*time.Minute, "the head of the node the reserve is read from", func() error {
		h, err := blockNumber(n.client)
		next = h
		return err
	})
	go func() {
		defer close(w.done)
		for {
			select {
			case <-w.stop:
				return
			case <-time.After(300 * time.Millisecond):
			}
			head, err := blockNumber(n.client)
			if err != nil {
				continue
			}
			for ; next <= head; next++ {
				var r reserveRead
				if err := n.client.Call(&r, "zbft_getStageBReserve", hexutil.EncodeUint64(next)); err != nil {
					break // the node is stopped or busy: the block is read again at the next tick
				}
				w.mu.Lock()
				w.checked++
				if !r.Whole || !r.Exact {
					w.bad = append(w.bad, fmt.Sprintf("block %d: held %s, notes %s, pools %s (counter %s), bonds %s, whole %v, exact %v",
						uint64(r.Number), r.Held.ToInt(), r.Shielded.ToInt(), r.Pools.ToInt(), r.Rewards.ToInt(), r.Bonds.ToInt(), r.Whole, r.Exact))
				}
				w.mu.Unlock()
			}
		}
	}()
	t.Cleanup(w.finish)
	return w
}

// finish ends the watch and fails the test with the first blocks which were wrong.
func (w *reserveWatch) finish() {
	select {
	case <-w.stop:
		return
	default:
	}
	close(w.stop)
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.bad) > 0 {
		first := w.bad
		if len(first) > 5 {
			first = first[:5]
		}
		w.t.Errorf("the reserve was wrong at %d of %d blocks, the first: %v", len(w.bad), w.checked, first)
	}
	if w.checked < 30 {
		w.t.Errorf("the reserve was read at %d blocks only", w.checked)
	}
	w.t.Logf("the reserve of the staking account held at all of %d blocks", w.checked)
}

// stopNode ends a validator for a while; startNode starts it again with its arguments and its data directory, and peers it with the others.
func (nw *network) stopNode(i int) { nw.nodes[i].interruptGeth() }

func (nw *network) startNode(i int, others []*node) {
	t, n := nw.t, nw.nodes[i]
	bin, env := nw.geth, []string{"PRIVATE_CONFIG=" + n.dir + "/bb.ipc"}
	if nw.nodeGeth != nil && nw.nodeGeth(i) != "" {
		bin = nw.nodeGeth(i)
	}
	if nw.nodeEnv != nil {
		env = append(env, nw.nodeEnv(i)...)
	}
	stop, interrupt := startCmd(t, n.dir, fmt.Sprintf("geth-again-%d.log", time.Now().UnixNano()), env, bin, n.gethArgs...)
	n.stopGeth, n.interruptGeth = stop, interrupt
	nw.stops = append(nw.stops, stop)
	eventually(t, time.Minute, fmt.Sprintf("rpc endpoint of node %d after it started again", i), func() error {
		_, err := blockNumber(n.client)
		return err
	})
	for _, other := range others {
		if other == n {
			continue
		}
		var added bool
		require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(other)))
		require.NoError(t, other.client.Call(&added, "admin_addPeer", enodeOf(n)))
	}
}

// A block as the test reads it: the transactions with their sender, target, input and price.
type liveBlock struct {
	Transactions []struct {
		Hash     common.Hash     `json:"hash"`
		From     common.Address  `json:"from"`
		To       *common.Address `json:"to"`
		Input    hexutil.Bytes   `json:"input"`
		GasPrice *hexutil.Big    `json:"gasPrice"`
		Value    *hexutil.Big    `json:"value"`
	} `json:"transactions"`
}

// liveReport is a report of an equivocation found in a block.
type liveReport struct {
	block  uint64
	hash   common.Hash
	from   common.Address
	input  []byte
	price  *big.Int
	status uint64
	gas    uint64
	value  *big.Int
}

// reportsIn finds the transactions with the operation 0x15 to the stage account in the blocks from..to, with their receipts.
func reportsIn(t *testing.T, n *node, from, to uint64) []liveReport {
	return opsIn(t, n, from, to, 0x15)
}

// opsIn finds the transactions with the operation `op` to the stage account in the blocks from..to, with their receipts.
func opsIn(t *testing.T, n *node, from, to uint64, op byte) []liveReport {
	t.Helper()
	var out []liveReport
	for b := from; b <= to; b++ {
		var blk liveBlock
		require.NoError(t, n.client.Call(&blk, "eth_getBlockByNumber", hexutil.EncodeUint64(b), true))
		for _, tx := range blk.Transactions {
			if tx.To == nil || *tx.To != params.ZBFTStakingAddress || len(tx.Input) == 0 || tx.Input[0] != op {
				continue
			}
			var rec liveReceipt
			require.NoError(t, n.client.Call(&rec, "eth_getTransactionReceipt", tx.Hash))
			out = append(out, liveReport{block: b, hash: tx.Hash, from: tx.From, input: tx.Input, price: tx.GasPrice.ToInt(),
				status: uint64(rec.Status), gas: uint64(rec.GasUsed), value: tx.Value.ToInt()})
		}
	}
	return out
}

// feesOfBlocks is the gas coin the transactions of the blocks from..to paid (gas used times the price of each): with `reward-share-bps`
// 10000 all of it goes to the pool of the term of the block, so the pool of a term is this sum over its blocks, less what the pool paid out.
func feesOfBlocks(t *testing.T, n *node, from, to uint64) *big.Int {
	t.Helper()
	sum := new(big.Int)
	for b := from; b <= to; b++ {
		var blk liveBlock
		require.NoError(t, n.client.Call(&blk, "eth_getBlockByNumber", hexutil.EncodeUint64(b), true))
		for _, tx := range blk.Transactions {
			var rec liveReceipt
			require.NoError(t, n.client.Call(&rec, "eth_getTransactionReceipt", tx.Hash))
			sum.Add(sum, new(big.Int).Mul(new(big.Int).SetUint64(uint64(rec.GasUsed)), tx.GasPrice.ToInt()))
		}
	}
	return sum
}

// requireUnit: the reward of an active key is the pool of the term divided by the keys counted active (the division rounds down; the
// remainder goes to the pool of the next term). The count is one of `counts`: a key which was reported guilty may still have been counted
// active by the last fold of its term, so the byzantine test accepts two counts, and the silent test one.
func requireUnit(t *testing.T, unit, pool *big.Int, counts ...int64) {
	t.Helper()
	for _, c := range counts {
		if new(big.Int).Quo(pool, big.NewInt(c)).Cmp(unit) == 0 {
			return
		}
	}
	t.Fatalf("the reward %s of an active key is not the pool %s divided by any of %v", unit, pool, counts)
}

// requireRate: a rate is the base of its verdict (the penalty of the guilt or of the silence, 0 for an active key) plus `slash-reveal-bps`
// for each reveal of the beacon the key missed in its term (at most one for each epoch of the term).
func requireRate(t *testing.T, what string, rate, base uint64) {
	t.Helper()
	_, reveal, _, _ := (&params.ZBFTConfig{}).Slashing()
	require.GreaterOrEqual(t, rate, base, what)
	require.Zero(t, (rate-base)%reveal, "%s: %d is %d plus a whole number of missed reveals of %d", what, rate, base, reveal)
	require.LessOrEqual(t, rate-base, reveal*uint64(liveTermLength/zbftEpochPeriod), "%s: more reveals than epochs", what)
}

func isGuilty(t *testing.T, n *node, seal common.Address) bool {
	t.Helper()
	var g bool
	require.NoError(t, n.client.Call(&g, "zbft_isGuilty", seal))
	return g
}

// A byzantine key, on a chain whose seats hold anonymous notes. Node 3 runs a geth built with the tag faulty and signs two prevotes of a
// round from the block 30 (before it, the chain pays three transactions of a high gas price, so the pool of the term 0 holds coin for the
// reward of the reporter). The nodes find it (the faulty one too: it sees its own second prevote), send the evidence as the operation 0x15 from their own accounts (one for each height they see, so up to four a block: one is paid, the others revert), and the chain
// marks the key guilty; when the window of the term 0 closes the settlement writes its record with the rate of its guilt, and the seat
// which holds the key, which never registered, exits and unshields: the coin it gets is the seat less the penalty (and less the two fees),
// and the honest seat which exits next to it gets its reward. The accounting of the reserved account holds at the end.
func TestZBFTStageBByzantineKeyLive(t *testing.T) {
	tl := buildLiveTools(t)
	const reportReward = 1_000_000_000_000_000 // 0.001 coin: below the bound of the genesis (twice the reward under the least penalty)
	lc := startLiveStageBNetwork(t, tl, withByzantineNode(3, 30), withReportReward(reportReward))
	run := newLiveRun(t, tl, lc)
	nodes := lc.nw.nodes
	watchReserve(t, nodes[0])
	acct := lc.sender(t, 0, nodes[0]) // the account of the transactions of the test: a node account would share its nonce with the reports
	fee, price := big.NewInt(liveRelayFee), big.NewInt(liveGasPrice)
	seatBig := big.NewInt(seatSize)

	waitForBlock(t, nodes, 4)
	info := stageBOf(t, nodes[0], nil)
	gas := info.Gas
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
	require.Greater(t, pool.Pool.ToInt().Cmp(big.NewInt(reportReward)), 0, "the pool of the term 0 holds more than the reward of the reporter")

	// ---- the five registrations for the term 1, from an account which is no node's (the nodes send the reports from theirs: a nonce is not shared)
	regs := run.registrations(run.fetch(nodes[2]), acct)
	last, _ := run.sendAll(nodes, acct, gas["register"], regs)
	require.Less(t, last, uint64(info.Registration.CloseBlock), "the registrations are in the window")

	// ---- the fault starts at the block 30: the nodes find the second prevote and report it
	for i, n := range nodes {
		eventually(t, 6*time.Minute, fmt.Sprintf("the key of the node 3 is guilty on node %d", i), func() error {
			if !isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[3].seal.PublicKey)) {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
	}
	for i := 0; i < 3; i++ {
		for j, n := range nodes {
			require.False(t, isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[i].seal.PublicKey)), "the key of node %d is honest (asked of node %d)", i, j)
		}
	}
	// the key is guilty from the first report. Each node sends the evidence of a key once, and not at all when the key is guilty on the chain
	// already (backend/evidence_send.go), so how many nodes sent one before the first was mined is a matter of timing (one on a fast runner,
	// as the CI run of the pull request of round 31 shows): the test does not wait for a second one. The report which reverts is made here:
	// the same report again, from an account of the test, is mined with status 0 and costs its sender gas only.
	var reports []liveReport
	eventually(t, 3*time.Minute, "a report is in a block", func() error {
		reports = reportsIn(t, nodes[0], 30, mustBlock(t, nodes[0]))
		if len(reports) == 0 {
			return fmt.Errorf("no report yet")
		}
		return nil
	})
	first := reports[0]
	again := sendAndWaitStatus(t, nodes, 0, map[string]interface{}{
		"from": acct.address, "to": params.ZBFTStakingAddress, "gas": "0xf4240", "data": hexutil.Encode(first.input),
	}, 0)
	require.NotZero(t, again.GasUsed, "the report which reverts costs gas")
	reports = reportsIn(t, nodes[0], 30, mustBlock(t, nodes[0]))
	var paid []liveReport
	for _, rp := range reports {
		require.True(t, isAccountOf(nodes, rp.from) || rp.from == acct.address, "the report comes from the account of a node or of the test: %s", rp.from.Hex())
		if rp.status == 1 {
			paid = append(paid, rp)
		}
	}
	require.Len(t, paid, 1, "the key is reported once: the other reports are mined with status 0 and cost gas only (%d reports)", len(reports))
	require.Greater(t, len(reports), len(paid), "the report sent again reverts")
	t.Logf("%d reports in the blocks 30 to the head (the evidence of the nodes and the one sent again)", len(reports))
	// the reporter was paid the reward from the pool at the block of the report: its balance went up by the reward less the gas it paid
	rp := paid[0]
	delta := new(big.Int).Sub(balanceAt(t, nodes[0], rp.from, rp.block), balanceAt(t, nodes[0], rp.from, rp.block-1))
	cost := new(big.Int) // the gas of every report of that account in the block: a node sends one evidence for each height it sees
	for _, other := range reports {
		if other.from == rp.from && other.block == rp.block {
			cost.Add(cost, new(big.Int).Mul(new(big.Int).SetUint64(other.gas), other.price))
		}
	}
	require.Equal(t, big.NewInt(reportReward), new(big.Int).Add(delta, cost), "the reporter is paid report-reward, less the gas of its transaction")

	// ---- the term 1: the next key of the byzantine node (registered by a seat of no key) is reported too, and then the verdict list of the
	// term 0 closes. New notes are open from the term 1: a deposit makes the seats eight, so that an exit leaves seven.
	waitForBlockWithin(t, nodes, liveTermLength+4, 10*time.Minute)
	deposit := func() *liveReceipt {
		chainFile := run.fetch(nodes[1])
		nonce := nonceOf(t, acct)
		out := tl.path("deposit.hex")
		tl.runWallet(t, "deposit", "-chain", chainFile, "-keys", tl.keys, "-origin", acct.address.Hex(), "-nonce", fmt.Sprint(nonce),
			"-note-out", tl.path("deposit-seat.json"), "-out", out)
		h, err := submit(t, acct, nonce, seatBig, gas["deposit"], readHex(t, out))
		require.NoError(t, err)
		return mined(t, nodes, h, 1)
	}
	require.True(t, stageBOf(t, nodes[0], nil).NewNotesOpen)
	dep1 := deposit()
	require.Equal(t, uint64(liveGenesisSeat+1), uint64(stageBOf(t, nodes[0], hexutil.EncodeBig(dep1.BlockNumber.ToInt())).Live))

	waitJudged(t, nodes, 1, 8*time.Minute)
	recs := recordsOf(t, nodes, 0)
	require.Len(t, recs, liveKeyedSeats, "one record for each key of the term 0")
	slashBps, _, _, _ := (&params.ZBFTConfig{}).Slashing() // the config of the test sets none: the defaults
	var unit *big.Int
	for i := 0; i < liveKeyedSeats; i++ {
		rec, ok := recs[lc.nodes[i].key0.KeyHash]
		require.True(t, ok, "the record of the key %d", i)
		if i == 3 {
			requireRate(t, "the guilty key: the rate of its guilt", rec.Rate, slashBps)
			require.Zero(t, rec.Reward.Sign(), "a guilty key has no reward")
			continue
		}
		requireRate(t, "an honest key: no penalty but the reveals it missed", rec.Rate, 0)
		require.Equal(t, 1, rec.Reward.Sign(), "an honest key has a reward: the pool of the term holds coin")
		if unit == nil {
			unit = rec.Reward
		}
		require.Equal(t, unit, rec.Reward, "every active key has the same reward")
	}
	// the pool of the term 0: the gas coin of its blocks (all of it, reward-share-bps is 10000) less the reward the reporter was paid
	pool0 := new(big.Int).Sub(feesOfBlocks(t, nodes[0], 1, liveTermLength), big.NewInt(reportReward))
	requireUnit(t, unit, pool0, 3, 4)
	// the key of the term 1 which the faulty node holds equivocates too: the chain finds it and marks it guilty (the chain went on: the
	// blocks of the term 1 and the verdict list are made with it in the committee)
	for i, n := range nodes {
		eventually(t, 5*time.Minute, fmt.Sprintf("the term 1 key of the node 3 is guilty on node %d", i), func() error {
			if !isGuilty(t, n, crypto.PubkeyToAddress(lc.nodes[3].nextSeal.PublicKey)) {
				return fmt.Errorf("not guilty yet")
			}
			return nil
		})
	}

	// ---- a report of the same evidence after the window of the term 0 closed is mined and does nothing: no payment, the same rate
	stored := paid[0] // the report of the key of the term 0, kept from before: the key it names was erased by the settlement of its term
	require.NotZero(t, stored.block)
	balBefore := balanceAt(t, nodes[0], acct.address, mustBlock(t, nodes[0]))
	h, err := submit(t, acct, nonceOf(t, acct), big.NewInt(0), 1_000_000, stored.input)
	require.NoError(t, err)
	rec := mined(t, nodes, h, 0)
	require.Equal(t, new(big.Int).Mul(new(big.Int).SetUint64(uint64(rec.GasUsed)), price),
		new(big.Int).Sub(balBefore, balanceAt(t, nodes[0], acct.address, rec.BlockNumber.ToInt().Uint64())), "a late report costs its gas and pays nothing")
	require.True(t, isGuilty(t, nodes[0], crypto.PubkeyToAddress(lc.nodes[3].seal.PublicKey)))
	after := recordsOf(t, nodes, 0)
	require.Equal(t, fmt.Sprint(recs), fmt.Sprint(after), "the verdict list does not change")

	// ---- the penalty is carried into REAL proofs: the guilty seat exits and unshields, and the coin it gets is the seat less the penalty
	exitAndUnshield := func(note string, to common.Address) (value, got *big.Int) {
		chainFile := run.fetch(nodes[2])
		valueNote, exitTx := tl.path("value.json"), tl.path("exit.hex")
		tl.runWallet(t, "exit", "-chain", chainFile, "-keys", tl.keys, "-note", note, "-relayer", acct.address.Hex(), "-note-out", valueNote, "-out", exitTx)
		value = noteValue(t, valueNote)
		h, err := submit(t, acct, nonceOf(t, acct), big.NewInt(0), gas["exit"], readHex(t, exitTx))
		require.NoError(t, err)
		mined(t, nodes, h, 1)
		// the whole value less the fee goes to the address (the change note holds 0)
		amount := new(big.Int).Sub(value, fee)
		chainFile = run.fetch(nodes[3])
		rest, unTx := tl.path("rest.json"), tl.path("unshield.hex")
		tl.runWallet(t, "unshield", "-chain", chainFile, "-keys", tl.keys, "-note", valueNote, "-amount", amount.String(), "-to", to.Hex(),
			"-relayer", acct.address.Hex(), "-note-out", rest, "-out", unTx)
		h, err = submit(t, acct, nonceOf(t, acct), big.NewInt(0), gas["unshield"], readHex(t, unTx))
		require.NoError(t, err)
		r := mined(t, nodes, h, 1)
		return value, balanceAt(t, nodes[0], to, r.BlockNumber.ToInt().Uint64())
	}
	guilty := recs[lc.nodes[3].key0.KeyHash]
	toGuilty := common.HexToAddress("0x00000000000000000000000000000000000fa11a")
	value, got := exitAndUnshield(lc.nodes[3].seat.note, toGuilty)
	wantValue := new(big.Int).Sub(new(big.Int).Sub(seatBig, penaltyOf(seatBig, guilty.Rate)), fee)
	require.Equal(t, wantValue, value, "the value note of the guilty seat: the seat less the penalty of its rate, less the fee of the exit")
	require.Equal(t, new(big.Int).Sub(wantValue, fee), got, "the address got the value less the fee of the unshield")
	require.Equal(t, -1, got.Cmp(new(big.Int).Sub(seatBig, new(big.Int).Mul(fee, big.NewInt(2)))), "the guilty seat got less than an honest one without a reward would")

	// the honest seat of the node 2, which never registered, gets its reward: the seat, less its rate (the reveals), plus the unit, less the fees
	dep2 := deposit()
	require.Equal(t, uint64(liveGenesisSeat+1), uint64(stageBOf(t, nodes[0], hexutil.EncodeBig(dep2.BlockNumber.ToInt())).Live))
	honestRec := recs[lc.nodes[2].key0.KeyHash]
	toHonest := common.HexToAddress("0x000000000000000000000000000000000000600d")
	value, got = exitAndUnshield(lc.nodes[2].seat.note, toHonest)
	wantValue = new(big.Int).Add(new(big.Int).Sub(seatBig, penaltyOf(seatBig, honestRec.Rate)), honestRec.Reward)
	wantValue.Sub(wantValue, fee)
	require.Equal(t, wantValue, value, "the value note of the honest seat: the seat plus its reward, less the fee")
	require.Equal(t, new(big.Int).Sub(wantValue, fee), got)

	// ---- the chain is whole: every node ran every proof, and the reserved account holds what the counters say
	tail := mustBlock(t, nodes[0]) + 2
	requireSameState(t, nodes, tail)
	requireReserve(t, nodes[0])
	t.Logf("guilty rate %d, honest rate %d, unit %s, report at block %d", guilty.Rate, honestRec.Rate, unit, rp.block)
}

func isAccountOf(nodes []*node, a common.Address) bool {
	for _, n := range nodes {
		if n.address == a {
			return true
		}
	}
	return false
}

// A silent key, on a chain whose seats hold anonymous notes. Node 3 stops at the block 5 and is back at the block 150: it is absent from
// the activity proofs of most of the term 0, so the key is judged silent when the window closes, and its record has the rate silent-bps
// (and the reveals it missed). The seat which holds the key then registers for the term 2 (the window opens when the list of the term 0 is
// out): the proof applies the verdict, and the new note holds the seat less the penalty, less the fee. An honest seat registers next to it
// and its note holds the reward. A registration for the term 2 before the list is out is refused by the node.
func TestZBFTStageBSilentKeyLive(t *testing.T) {
	tl := buildLiveTools(t)
	const silentBps = 500
	lc := startLiveStageBNetwork(t, tl, withSilentBps(silentBps))
	run := newLiveRun(t, tl, lc)
	nodes := lc.nw.nodes
	watchReserve(t, nodes[0])
	up := nodes[:3]
	fee, price := big.NewInt(liveRelayFee), big.NewInt(liveGasPrice)
	seatBig := big.NewInt(seatSize)
	relayer := nodes[0]

	waitForBlock(t, nodes, 5)
	gas := stageBOf(t, nodes[0], nil).Gas
	lc.nw.stopNode(3)
	started := time.Now()

	// ---- the registrations for the term 1 are made while the node is down (a quorum of three of four makes the blocks)
	regs := run.registrations(run.fetch(nodes[1]), relayer)
	closeBlock := uint64(stageBOf(t, nodes[0], nil).Registration.CloseBlock)
	last, _ := run.sendAll(up, relayer, gas["register"], regs)
	require.Less(t, last, closeBlock)

	// ---- the node is back at the block 150: it was absent from about 145 of the 240 blocks of its term
	waitForBlockWithin(t, up, 150, 15*time.Minute)
	var part struct {
		Missed float64 `json:"missed"`
	}
	require.NoError(t, nodes[0].client.Call(&part, "zbft_getParticipation", crypto.PubkeyToAddress(lc.nodes[3].seal.PublicKey)))
	require.GreaterOrEqual(t, part.Missed, float64(100), "the stopped key is absent from most of the blocks counted so far")
	t.Logf("150 blocks in %s; the stopped key missed %v", time.Since(started).Round(time.Second), part.Missed)
	lc.nw.startNode(3, nodes)
	waitForBlockWithin(t, nodes, 160, 5*time.Minute)

	// ---- the rotation is made by the five registered keys, and the term 1 has them
	waitForBlockWithin(t, nodes, closeBlock+1, 8*time.Minute)
	for i, n := range nodes {
		var rot rotationInfo
		require.NoError(t, n.client.Call(&rot, "zbft_getRotation", 1), "node %d", i)
		require.Equal(t, rotationInfo{State: "accepted", Keys: 5, Named: 0}, rot, "node %d", i)
	}

	// ---- in the term 1 and before the verdict list of the term 0 is out, a registration for the term 2 is refused (a real proof: the node
	// refuses it for its list, not its proof)
	waitForBlockWithin(t, nodes, liveTermLength+1, 10*time.Minute)
	early := stageBOf(t, nodes[0], nil)
	require.Equal(t, uint64(0), uint64(early.JudgedCount), "the list of the term 0 is not out yet")
	dataEarly, _ := run.register(run.fetch(nodes[1]), lc.nodes[3].seat.note, lc.extra[0], 2, relayer)
	_, err := submit(t, relayer, nonceOf(t, relayer), big.NewInt(0), gas["register"], dataEarly)
	require.Error(t, err, "a registration for the term 2 before the list of the term 0 is out (the list closes at the block 250: if this accepted it, the host was too slow, head %d)", mustBlock(t, nodes[0]))
	t.Logf("the node refuses it: %v", err)
	require.Contains(t, err.Error(), "not out yet")

	// ---- the list is out: the silent key has the rate of the silent penalty, the active ones have their reward
	waitJudged(t, nodes, 1, 8*time.Minute)
	recs := recordsOf(t, nodes, 0)
	require.Len(t, recs, liveKeyedSeats)
	var unit *big.Int
	for i := 0; i < liveKeyedSeats; i++ {
		rec := recs[lc.nodes[i].key0.KeyHash]
		if i == 3 {
			requireRate(t, "the silent key: the rate of a silent key", rec.Rate, silentBps)
			require.Zero(t, rec.Reward.Sign(), "a silent key has no reward")
			continue
		}
		requireRate(t, "an active key: no penalty but the reveals it missed", rec.Rate, 0)
		require.Equal(t, 1, rec.Reward.Sign())
		if unit == nil {
			unit = rec.Reward
		}
		require.Equal(t, unit, rec.Reward, "every active key has the same reward")
	}
	requireUnit(t, unit, feesOfBlocks(t, nodes[0], 1, liveTermLength), 3)

	// ---- the registration window of the term 2 is open: both seats register, and the proofs apply the verdicts of the term 0
	info := stageBOf(t, nodes[0], nil)
	require.True(t, info.Registration.Open)
	require.Equal(t, uint64(2), uint64(info.Registration.Term))
	chainFile := run.fetch(nodes[1])
	dataSilent, noteSilent := run.register(chainFile, lc.nodes[3].seat.note, lc.extra[0], 2, relayer)
	dataHonest, noteHonest := run.register(chainFile, lc.nodes[2].seat.note, lc.extra[1], 2, relayer)
	silentRec, honestRec := recs[lc.nodes[3].key0.KeyHash], recs[lc.nodes[2].key0.KeyHash]
	// what the note holds is the balance the circuit computed: the seat, less floor(seat * rate / 10000), plus the reward, less the fee
	wantSilent := new(big.Int).Sub(new(big.Int).Sub(seatBig, penaltyOf(seatBig, silentRec.Rate)), fee)
	wantHonest := new(big.Int).Sub(new(big.Int).Add(new(big.Int).Sub(seatBig, penaltyOf(seatBig, honestRec.Rate)), honestRec.Reward), fee)
	require.Equal(t, wantSilent, noteBal(t, noteSilent), "the new note of the silent seat")
	require.Equal(t, wantHonest, noteBal(t, noteHonest), "the new note of the honest seat")

	before := balanceAt(t, nodes[0], relayer.address, mustBlock(t, nodes[0]))
	last, gasUsed := run.sendAll(nodes, relayer, gas["register"], []liveReg{{data: dataSilent}, {data: dataHonest}})
	after := balanceAt(t, nodes[0], relayer.address, last)
	want := new(big.Int).Sub(new(big.Int).Mul(big.NewInt(2), fee), new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), price))
	require.Equal(t, want, new(big.Int).Sub(after, before), "the relayer: two relay fees less the gas")
	// the registrations are in the window, and a note which registered cannot register again with the same proof
	require.Less(t, last, uint64(info.Registration.CloseBlock))
	_, err = submit(t, relayer, nonceOf(t, relayer), big.NewInt(0), gas["register"], dataSilent)
	require.Error(t, err)
	require.Contains(t, err.Error(), "the nullifier is spent")

	tail := mustBlock(t, nodes[0]) + 2
	requireSameState(t, nodes, tail)
	requireReserve(t, nodes[0])
}
