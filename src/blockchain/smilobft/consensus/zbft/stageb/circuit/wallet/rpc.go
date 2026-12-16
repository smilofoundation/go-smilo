package wallet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The topic of the log which tells of a leaf of the note tree: keccak256("StageBLeaf(uint64,bytes32)"); the index is the second topic and
// the commitment the data. The node's tests check this value against its own (core/vm). The logs come from the reserved account.
const (
	LeafTopic    = "0xe5da40c4b13b103f0d3b41656cc49c4c65437f8837275cb708f2946416290771"
	StakeAddress = "0x0000000000000000000000000000000000005a42"
	// LogWindow is the number of blocks of one eth_getLogs call: nodes refuse a very large range.
	LogWindow = 5000
)

// Client talks JSON-RPC to a node. It sends nothing which names a note, a nullifier or a seat: it reads all the public data and finds its
// own note on its side.
type Client struct {
	URL  string
	HTTP *http.Client
}

// NewClient makes a client of the HTTP JSON-RPC endpoint of a node.
func NewClient(url string) *Client {
	return &Client{URL: url, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

type rpcReq struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int           `json:"id"`
	Method  string        `json:"method"`
	Params  []interface{} `json:"params"`
}

type rpcResp struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Call makes one JSON-RPC call and decodes the result into out.
func (c *Client) Call(ctx context.Context, out interface{}, method string, params ...interface{}) error {
	if params == nil {
		params = []interface{}{}
	}
	body, err := json.Marshal(rpcReq{JSONRPC: "2.0", ID: 1, Method: method, Params: params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	var r rpcResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("wallet: %s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("wallet: %s: %s", method, r.Error.Message)
	}
	if string(r.Result) == "null" {
		return fmt.Errorf("wallet: %s: null", method)
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("wallet: %s: %w", method, err)
	}
	return nil
}

// The answers of the node (consensus/zbft/backend/api_stageb.go).
type rpcBlock struct {
	Number string `json:"blockNumber"`
	Hash   string `json:"blockHash"`
}

type rpcInfo struct {
	rpcBlock
	NoteCount    string `json:"noteCount"`
	GenesisNotes string `json:"genesisNoteCount"`
	NoteRoot     string `json:"noteRoot"`
	JudgedCount  string `json:"judgedCount"`
	VerdictAcc   string `json:"verdictAcc"`
	Domain       string `json:"domain"`
	SeatSize     string `json:"seatSize"`
	SeatFloor    string `json:"seatFloor"`
	RelayFee     string `json:"relayFee"`
	Term         string `json:"term"`
	Registration struct {
		Term string `json:"term"`
	} `json:"registration"`
}

type rpcGenesis struct {
	rpcBlock
	Notes []string `json:"notes"`
}

type rpcRecords struct {
	rpcBlock
	JudgedCount string  `json:"judgedCount"`
	VerdictAcc  string  `json:"verdictAcc"`
	Term        string  `json:"term"`
	Count       string  `json:"count"`
	Complete    bool    `json:"complete"`
	Root        *string `json:"root"`
	Records     []struct {
		Index   string `json:"index"`
		KeyHash string `json:"keyHash"`
		Reward  string `json:"reward"`
		Rate    string `json:"rate"`
	} `json:"records"`
}

type rpcLog struct {
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
	BlockNumber string   `json:"blockNumber"`
	Removed     bool     `json:"removed"`
	Address     string   `json:"address"`
}

// The bounds of the data of the chain (the depths of its trees: 32 for the notes, 16 for the terms and for a list): a node which states
// more is lying, and the wallet does not follow it (it would make calls for as long as the node cares to answer).
const (
	MaxNotes   = uint64(1) << 32
	MaxTerms   = uint64(1) << 16
	MaxRecords = uint64(1) << 16
)

// ErrUnknownRoot is the answer when the node does not know the root of the notes as one a proof may name: a proof of it would be refused.
var ErrUnknownRoot = errors.New("wallet: the node does not know the root of these notes as one a proof may name: fetch again")

// maxPage is the most records a call returns (the node refuses more).
const maxPage = 256

func hexU(s string) (uint64, error) {
	v, ok := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
	if !ok || !v.IsUint64() {
		return 0, fmt.Errorf("wallet: %q is not a number", s)
	}
	return v.Uint64(), nil
}

// hexDec turns a quantity of the node (0x...) into decimal.
func hexDec(s string) (string, error) {
	v, ok := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
	if !ok {
		return "", fmt.Errorf("wallet: %q is not a number", s)
	}
	return v.String(), nil
}

// Fetch reads the public data a proof needs, all at one block: the numbers, the genesis notes, every leaf of the logs and the records
// of every closed list. It checks what it can without trusting the node: the leaves are contiguous, the tree they make has the root
// the node says, the lists make the accumulator the node says, and the node knows the root as one a proof may name.
func (c *Client) Fetch(ctx context.Context) (*Chain, error) {
	var info rpcInfo
	if err := c.Call(ctx, &info, "zbft_getStageB"); err != nil {
		return nil, err
	}
	at := map[string]string{"blockHash": info.Hash} // every later call reads this block
	number, err := hexU(info.Number)
	if err != nil {
		return nil, err
	}
	noteCount, err := hexU(info.NoteCount)
	if err != nil {
		return nil, err
	}
	genCount, err := hexU(info.GenesisNotes)
	if err != nil {
		return nil, err
	}
	judged, err := hexU(info.JudgedCount)
	if err != nil {
		return nil, err
	}
	if genCount > noteCount {
		return nil, errors.New("wallet: more genesis notes than notes")
	}
	if noteCount > MaxNotes || judged > MaxTerms {
		return nil, fmt.Errorf("wallet: the node states %d notes and %d judged terms, more than the trees of the chain hold", noteCount, judged)
	}

	chain := &Chain{Domain: info.Domain, VerdictAcc: info.VerdictAcc}
	for _, f := range []struct {
		dst *string
		src string
	}{{&chain.SeatSize, info.SeatSize}, {&chain.SeatFloor, info.SeatFloor}, {&chain.RelayFee, info.RelayFee}} {
		if *f.dst, err = hexDec(f.src); err != nil {
			return nil, err
		}
	}
	if chain.Term, err = hexU(info.Term); err != nil {
		return nil, err
	}
	if chain.RegTerm, err = hexU(info.Registration.Term); err != nil {
		return nil, err
	}
	chain.JudgedCount = judged

	var gen rpcGenesis
	if err := c.Call(ctx, &gen, "zbft_getGenesisNotes"); err != nil {
		return nil, err
	}
	if uint64(len(gen.Notes)) != genCount {
		return nil, fmt.Errorf("wallet: %d genesis notes, the node counts %d", len(gen.Notes), genCount)
	}
	chain.Notes = append(chain.Notes, gen.Notes...)

	// the leaves of the logs, from the first block to the block read, in windows
	leaves := map[uint64]string{}
	for from := uint64(0); from <= number; from += LogWindow {
		to := from + LogWindow - 1
		if to > number {
			to = number
		}
		var logs []rpcLog
		filter := map[string]interface{}{"fromBlock": fmt.Sprintf("0x%x", from), "toBlock": fmt.Sprintf("0x%x", to), "address": StakeAddress,
			"topics": []interface{}{LeafTopic}}
		if err := c.Call(ctx, &logs, "eth_getLogs", filter); err != nil {
			return nil, err
		}
		for _, l := range logs {
			if l.Removed || len(l.Topics) != 2 || !strings.EqualFold(l.Topics[0], LeafTopic) {
				continue
			}
			if !strings.EqualFold(l.Address, StakeAddress) {
				return nil, fmt.Errorf("wallet: a leaf log of the address %s, not the staking account", l.Address)
			}
			idx, err := hexU(l.Topics[1])
			if err != nil {
				return nil, err
			}
			if _, dup := leaves[idx]; dup {
				return nil, fmt.Errorf("wallet: the leaf %d is logged twice", idx)
			}
			leaves[idx] = l.Data
		}
	}
	if uint64(len(leaves)) != noteCount-genCount {
		return nil, fmt.Errorf("wallet: %d leaves in the logs, %d expected", len(leaves), noteCount-genCount)
	}
	idxs := make([]uint64, 0, len(leaves))
	for i := range leaves {
		idxs = append(idxs, i)
	}
	sort.Slice(idxs, func(a, b int) bool { return idxs[a] < idxs[b] })
	for k, i := range idxs {
		if i != genCount+uint64(k) {
			return nil, fmt.Errorf("wallet: the logs have the leaf %d where %d is next", i, genCount+uint64(k))
		}
		chain.Notes = append(chain.Notes, leaves[i])
	}

	// the records of the closed lists
	for term := uint64(0); term < judged; term++ {
		var list []Record
		for from := uint64(0); ; {
			var page rpcRecords
			if err := c.Call(ctx, &page, "zbft_getVerdictRecords", term, from, maxPage, at); err != nil {
				return nil, err
			}
			if page.Hash != info.Hash || !page.Complete {
				return nil, fmt.Errorf("wallet: the list of the term %d is not complete at the block read", term)
			}
			n, err := hexU(page.Count)
			if err != nil {
				return nil, err
			}
			if n > MaxRecords {
				return nil, fmt.Errorf("wallet: the node states %d records for the term %d, a list holds %d", n, term, MaxRecords)
			}
			for k, r := range page.Records {
				i, err := hexU(r.Index)
				if err != nil || i != from+uint64(k) {
					return nil, fmt.Errorf("wallet: the term %d: the record %d is out of order", term, from+uint64(k))
				}
				reward, err := hexDec(r.Reward)
				if err != nil {
					return nil, err
				}
				rate, err := hexU(r.Rate)
				if err != nil {
					return nil, err
				}
				list = append(list, Record{KeyHash: r.KeyHash, Reward: reward, Rate: rate})
			}
			from = uint64(len(list))
			if from >= n {
				if from != n {
					return nil, fmt.Errorf("wallet: the term %d has %d records, the node counts %d", term, from, n)
				}
				break
			}
			if len(page.Records) == 0 {
				return nil, fmt.Errorf("wallet: the term %d: an empty page before the end", term)
			}
		}
		chain.Lists = append(chain.Lists, list)
	}

	// what the node said must be what the data make
	v, err := chain.view()
	if err != nil {
		return nil, err
	}
	root := v.tree.Root()
	if want := strings.ToLower(info.NoteRoot); Hex(root) != want {
		return nil, fmt.Errorf("wallet: the leaves make the root %s, the node says %s", Hex(root), want)
	}
	var known bool
	if err := c.Call(ctx, &known, "zbft_isKnownNoteRoot", Hex(root), at); err != nil {
		return nil, err
	}
	if !known {
		return nil, ErrUnknownRoot
	}
	chain.Sealed = true
	return chain, nil
}
