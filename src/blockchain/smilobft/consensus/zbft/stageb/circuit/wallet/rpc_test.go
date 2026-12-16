package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// mock is a node of the answers of consensus/zbft/backend/api_stageb.go (the field names and the hex quantities are checked against the real
// ones by the node's test, TestStageBWalletGolden, whose golden file TestRPCShapesAreTheNodes reads here).
type mock struct {
	t            *testing.T
	chain        *Chain
	genesis      int
	block        uint64
	hash         string
	breakIt      func(method string, params []json.RawMessage, result map[string]interface{}) // changes an answer
	logsFrom     []uint64                                                                     // the windows asked
	skipLog      map[int]bool                                                                 // leaves the logs leave out
	reindex      map[int]int
	removed      map[int]bool
	otherAccount bool
	unknownRoot  bool
	dupLog       map[int]bool // leaves the logs give twice
}

func q(n uint64) string { return fmt.Sprintf("0x%x", n) }

func qdec(s string) string {
	v, _ := new(big.Int).SetString(s, 10)
	return "0x" + v.Text(16)
}

func newMock(t *testing.T) *mock {
	var notes []string
	for i := 0; i < 11; i++ {
		notes = append(notes, Hex(circuit.Hash(fe(100), fe(uint64(i)))))
	}
	c := &Chain{Domain: Hex(fe(5)), SeatSize: "1000000", SeatFloor: "800000", RelayFee: "1000", Term: 2, RegTerm: 3, JudgedCount: 2, Notes: notes,
		Lists: [][]Record{{{KeyHash: Hex(fe(7)), Reward: "10", Rate: 100}, {KeyHash: Hex(fe(8)), Reward: "0", Rate: 0}}, {{KeyHash: Hex(fe(9)), Reward: "1", Rate: 1}}}}
	acc, err := c.Check()
	require.NoError(t, err)
	c.VerdictAcc = Hex(acc)
	return &mock{t: t, chain: c, genesis: 4, block: 12000, hash: Hex(fe(0xb10c))}
}

func (m *mock) indexOf(i int) int {
	if j, ok := m.reindex[i]; ok {
		return j
	}
	return i
}

func (m *mock) serve() (*Client, func()) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		require.NoError(m.t, json.NewDecoder(r.Body).Decode(&req))
		var out interface{}
		switch req.Method {
		case "zbft_getStageB":
			root, err := m.chain.NoteRoot()
			require.NoError(m.t, err)
			out = map[string]interface{}{"blockNumber": q(m.block), "blockHash": m.hash, "noteCount": q(uint64(len(m.chain.Notes))), "genesisNoteCount": q(uint64(m.genesis)),
				"noteRoot": Hex(root), "judgedCount": q(m.chain.JudgedCount), "verdictAcc": m.chain.VerdictAcc, "domain": m.chain.Domain,
				"seatSize": qdec(m.chain.SeatSize), "seatFloor": qdec(m.chain.SeatFloor), "relayFee": qdec(m.chain.RelayFee), "term": q(m.chain.Term),
				"registration": map[string]interface{}{"term": q(m.chain.RegTerm), "open": true, "closeBlock": q(1)}}
		case "zbft_getGenesisNotes":
			out = map[string]interface{}{"blockNumber": q(m.block), "blockHash": m.hash, "notes": m.chain.Notes[:m.genesis]}
		case "eth_getLogs":
			var f struct{ FromBlock, ToBlock string }
			require.NoError(m.t, json.Unmarshal(req.Params[0], &f))
			var from, to uint64
			fmt.Sscanf(f.FromBlock, "0x%x", &from)
			fmt.Sscanf(f.ToBlock, "0x%x", &to)
			m.logsFrom = append(m.logsFrom, from)
			require.LessOrEqual(m.t, to-from+1, uint64(LogWindow))
			// the leaves are logged one in a block of 100 from the block 100 on: the leaf i at the block 100 * (i - genesis + 1)
			logs := []map[string]interface{}{}
			for i := m.genesis; i < len(m.chain.Notes); i++ {
				b := uint64(100 * (i - m.genesis + 1))
				if b >= from && b <= to && !m.skipLog[i] {
					l := map[string]interface{}{"topics": []string{LeafTopic, q(uint64(m.indexOf(i)))}, "data": m.chain.Notes[i], "blockNumber": q(b), "address": StakeAddress}
					if m.otherAccount {
						l["address"] = "0x00000000000000000000000000000000000000aa"
					}
					logs = append(logs, l)
					if m.dupLog[i] {
						logs = append(logs, l)
					}
					if m.removed[i] { // the same leaf, logged by a block which left the chain
						logs = append(logs, map[string]interface{}{"topics": l["topics"], "data": l["data"], "blockNumber": l["blockNumber"], "removed": true})
					}
				}
			}
			out = logs
		case "zbft_getVerdictRecords":
			var term, from, count uint64
			require.NoError(m.t, json.Unmarshal(req.Params[0], &term))
			require.NoError(m.t, json.Unmarshal(req.Params[1], &from))
			require.NoError(m.t, json.Unmarshal(req.Params[2], &count))
			require.LessOrEqual(m.t, count, uint64(256))
			list := m.chain.Lists[term]
			recs := []map[string]interface{}{}
			for i := from; i < uint64(len(list)) && i-from < count; i++ {
				recs = append(recs, map[string]interface{}{"index": q(i), "keyHash": list[i].KeyHash, "reward": qdec(list[i].Reward), "rate": q(list[i].Rate)})
			}
			out = map[string]interface{}{"blockNumber": q(m.block), "blockHash": m.hash, "judgedCount": q(m.chain.JudgedCount), "verdictAcc": m.chain.VerdictAcc,
				"term": q(term), "count": q(uint64(len(list))), "complete": true, "root": Hex(fe(1)), "records": recs}
		case "zbft_isKnownNoteRoot":
			out = !m.unknownRoot
		default:
			http.Error(w, "no method", 404)
			return
		}
		if m.breakIt != nil {
			if mm, ok := out.(map[string]interface{}); ok {
				m.breakIt(req.Method, req.Params, mm)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "result": out})
	}))
	return NewClient(srv.URL), srv.Close
}

func TestFetchRebuildsTheChain(t *testing.T) {
	m := newMock(t)
	c, done := m.serve()
	defer done()
	got, err := c.Fetch(context.Background())
	require.NoError(t, err)
	require.Equal(t, m.chain.Notes, got.Notes)
	require.Equal(t, m.chain.Lists, got.Lists)
	require.Equal(t, m.chain.VerdictAcc, got.VerdictAcc)
	require.Equal(t, uint64(2), got.Term)
	require.Equal(t, uint64(3), got.RegTerm)
	require.Equal(t, "1000", got.RelayFee)
	require.Equal(t, "800000", got.SeatFloor)
	require.True(t, got.Sealed)
	// the windows of the logs cover the chain from block 0 without a gap
	for i, from := range m.logsFrom {
		require.Equal(t, uint64(i)*LogWindow, from)
	}
	require.Equal(t, int(m.block/LogWindow)+1, len(m.logsFrom))
	// and the chain it made proves a note it found: the wallet finds its own commit among the leaves
	v, err := got.view()
	require.NoError(t, err)
	e, err := ParseElem(got.Notes[7])
	require.NoError(t, err)
	i, ok := v.tree.Find(e, v.tree.Count())
	require.True(t, ok)
	require.Equal(t, uint64(7), i)
}

func TestFetchRefusesWhatTheNodeDoesNotBack(t *testing.T) {
	type tc struct {
		name   string
		break_ func(method string, params []json.RawMessage, r map[string]interface{})
		want   string
	}
	cs := []tc{
		{"the node says another root", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["noteRoot"] = Hex(fe(999))
			}
		}, "leaves make the root"},
		{"the node counts a leaf the logs do not have", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["noteCount"] = q(13)
			}
		}, "leaves in the logs"},
		{"the genesis notes are not what the node counts", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["genesisNoteCount"] = q(5)
			}
		}, "genesis notes"},
		{"the head moved between the calls", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getVerdictRecords" {
				r["blockHash"] = Hex(fe(1))
			}
		}, "not complete at the block read"},
		{"a list which is not closed", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getVerdictRecords" {
				r["complete"] = false
			}
		}, "not complete"},
		{"the node says another accumulator", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["verdictAcc"] = Hex(fe(5))
			}
		}, "accumulator"},
		{"a record is missing", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getVerdictRecords" {
				r["count"] = q(3)
			}
		}, "an empty page before the end"},
		{"a record out of order", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getVerdictRecords" {
				if recs, ok := r["records"].([]map[string]interface{}); ok && len(recs) > 0 {
					recs[0]["index"] = q(5)
				}
			}
		}, "out of order"},
		{"more notes than the tree holds", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["noteCount"] = q(1<<32 + 1)
			}
		}, "more than the trees"},
		{"more judged terms than the accumulator holds", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getStageB" {
				r["judgedCount"] = q(1<<16 + 1)
			}
		}, "more than the trees"},
		{"a list longer than a list holds", func(method string, _ []json.RawMessage, r map[string]interface{}) {
			if method == "zbft_getVerdictRecords" {
				r["count"] = q(1<<16 + 1)
			}
		}, "a list holds"},
	}
	for _, c := range cs {
		t.Run(c.name, func(t *testing.T) {
			m := newMock(t)
			m.breakIt = c.break_
			cl, done := m.serve()
			defer done()
			_, err := cl.Fetch(context.Background())
			require.Error(t, err)
			require.Contains(t, err.Error(), c.want)
		})
	}
}

// A gap in the logs and a leaf logged twice are seen by the wallet whatever the node counts.
func TestFetchRefusesAGapAndADuplicateInTheLogs(t *testing.T) {
	m := newMock(t)
	m.skipLog = map[int]bool{6: true}
	cl, done := m.serve()
	_, err := cl.Fetch(context.Background())
	done()
	require.Error(t, err)
	require.Contains(t, err.Error(), "leaves in the logs", "one leaf is missing: the count differs")

	m = newMock(t)
	m.dupLog = map[int]bool{6: true}
	cl, done = m.serve()
	_, err = cl.Fetch(context.Background())
	done()
	require.Error(t, err)
	require.Contains(t, err.Error(), "logged twice")

	// the count matches and an index does not: the leaf 6 is logged as 30
	m = newMock(t)
	m.reindex = map[int]int{6: 30}
	cl, done = m.serve()
	defer done()
	_, err = cl.Fetch(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "where 6 is next")
}

// A log of a block which left the chain is not a leaf.
func TestFetchIgnoresRemovedLogs(t *testing.T) {
	m := newMock(t)
	m.removed = map[int]bool{6: true}
	cl, done := m.serve()
	defer done()
	got, err := cl.Fetch(context.Background())
	require.NoError(t, err)
	require.Equal(t, m.chain.Notes, got.Notes)
}

// A log of another account is not a leaf of the staking account, whatever its topics say.
func TestFetchRefusesALogOfAnotherAccount(t *testing.T) {
	m := newMock(t)
	m.otherAccount = true
	cl, done := m.serve()
	defer done()
	_, err := cl.Fetch(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "not the staking account")
}

func TestFetchRefusesARootTheNodeDoesNotKnow(t *testing.T) {
	m := newMock(t)
	m.unknownRoot = true
	cl, done := m.serve()
	defer done()
	_, err := cl.Fetch(context.Background())
	require.True(t, errors.Is(err, ErrUnknownRoot), "%v", err)
}
