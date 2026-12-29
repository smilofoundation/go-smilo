//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// delayProxy is a TCP proxy which holds every chunk of bytes for a time before it passes it on, in both directions and in order: a link with
// a fixed one way delay between two real processes, with no root and no `tc` (the machine has neither). The delay is read for each chunk, so it
// can be changed while the network runs.
type delayProxy struct {
	ln     net.Listener
	target string
	delay  *int64 // nanoseconds, shared by all proxies of a network
	wg     sync.WaitGroup
}

func newDelayProxy(t *testing.T, target string, delay *int64) *delayProxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &delayProxy{ln: ln, target: target, delay: delay}
	t.Cleanup(p.close)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *delayProxy) port() int { return p.ln.Addr().(*net.TCPAddr).Port }

func (p *delayProxy) close() { _ = p.ln.Close() }

func (p *delayProxy) serve(in net.Conn) {
	out, err := net.Dial("tcp", p.target)
	if err != nil {
		_ = in.Close()
		return
	}
	done := make(chan struct{}, 2)
	go func() { p.pipe(out, in); done <- struct{}{} }()
	go func() { p.pipe(in, out); done <- struct{}{} }()
	<-done
	_ = in.Close()
	_ = out.Close()
}

type chunk struct {
	at   time.Time
	data []byte
}

// pipe copies from src to dst, each chunk after the delay which was set when it was read.
func (p *delayProxy) pipe(dst io.Writer, src io.Reader) {
	queue := make(chan chunk, 1<<14)
	go func() {
		defer close(queue)
		buf := make([]byte, 32<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				queue <- chunk{time.Now().Add(time.Duration(atomic.LoadInt64(p.delay))), append([]byte(nil), buf[:n]...)}
			}
			if err != nil {
				return
			}
		}
	}()
	for c := range queue {
		if d := time.Until(c.at); d > 0 {
			time.Sleep(d)
		}
		if _, err := dst.Write(c.data); err != nil {
			for range queue { // let the reader end
			}
			return
		}
	}
}

// latencyNet puts a delay proxy in front of the p2p port (and the consensus port of a Tendermint chain) of every node. The nodes connect to the
// proxies, so every message between two of them takes the delay each way.
type latencyNet struct {
	delay int64
	p2p   []*delayProxy
	acn   []*delayProxy
}

func newLatencyNet(t *testing.T, nodes []*node, tendermint bool) *latencyNet {
	l := &latencyNet{}
	for _, n := range nodes {
		l.p2p = append(l.p2p, newDelayProxy(t, fmt.Sprintf("127.0.0.1:%d", n.p2pPort), &l.delay))
		if tendermint {
			l.acn = append(l.acn, newDelayProxy(t, fmt.Sprintf("127.0.0.1:%d", n.acnPort), &l.delay))
		}
	}
	return l
}

func (l *latencyNet) set(d time.Duration) { atomic.StoreInt64(&l.delay, int64(d)) }

// connect makes every node dial the proxy of every other node (the chains without discovery).
func (l *latencyNet) connect(t *testing.T, nodes []*node) {
	for i, n := range nodes {
		for j, other := range nodes {
			if i == j {
				continue
			}
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, l.p2p[j].port(), l.p2p[j].port()).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
}

// tendermintNodes are the nodes with the ports of the proxies, for the genesis of writeGenesis with the endpoints of the proxies in the enodes of the validators.
func (l *latencyNet) tendermintNodes(nodes []*node) []*node {
	out := make([]*node, len(nodes))
	for i, n := range nodes {
		c := *n
		c.p2pPort, c.acnPort = l.p2p[i].port(), l.acn[i].port()
		out[i] = &c
	}
	return out
}

type latencySample struct {
	included time.Duration // from the submission to a receipt
	final    time.Duration // from the submission to a finalized block which holds the transaction
}

// measureLatency submits `count` transactions from node 0, one at a time (every few seconds, at a random phase of the block period), and
// reports the times at which node 0 shows the receipt and a finalized block which holds it. A Tendermint chain has no finalized tag: its block
// is final when it is in the chain.
func measureLatency(t *testing.T, nodes []*node, count int, tendermint bool) []latencySample {
	t.Helper()
	var out []latencySample
	for i := 0; i < count; i++ {
		time.Sleep(time.Duration(300+(i*397)%900) * time.Millisecond) // the phase against the block period
		args := map[string]interface{}{"from": nodes[0].address.Hex(), "to": nodes[0].address.Hex(), "value": "0x1", "gas": "0x5208", "gasPrice": "0x3b9aca00"}
		start := time.Now()
		var hash common.Hash
		require.NoError(t, nodes[0].client.Call(&hash, "eth_sendTransaction", args))
		var number uint64
		var included time.Duration
		deadline := start.Add(60 * time.Second)
		for {
			var r *txReceipt
			if err := nodes[0].client.Call(&r, "eth_getTransactionReceipt", hash); err == nil && r != nil && r.BlockNumber != nil {
				number, included = r.BlockNumber.ToInt().Uint64(), time.Since(start)
				break
			}
			require.True(t, time.Now().Before(deadline), "no receipt in 60 s")
			time.Sleep(5 * time.Millisecond)
		}
		final := included
		if !tendermint {
			for {
				var fin struct{ Number *hexutil.Big }
				if err := nodes[0].client.Call(&fin, "eth_getBlockByNumber", "finalized", false); err == nil && fin.Number != nil && fin.Number.ToInt().Uint64() >= number {
					final = time.Since(start)
					break
				}
				require.True(t, time.Now().Before(deadline), "the block %d did not become final in 60 s", number)
				time.Sleep(5 * time.Millisecond)
			}
		}
		out = append(out, latencySample{included, final})
		time.Sleep(time.Duration(1500) * time.Millisecond)
	}
	return out
}

func summarize(samples []latencySample, pick func(latencySample) time.Duration) string {
	if len(samples) == 0 {
		return "no samples"
	}
	v := make([]time.Duration, len(samples))
	var sum time.Duration
	for i, s := range samples {
		v[i] = pick(s)
		sum += v[i]
	}
	sort.Slice(v, func(a, b int) bool { return v[a] < v[b] })
	round := func(d time.Duration) time.Duration { return d.Round(10 * time.Millisecond) }
	return fmt.Sprintf("mean %v median %v p90 %v max %v (n=%d)", round(sum/time.Duration(len(v))), round(v[len(v)/2]), round(v[len(v)*9/10]), round(v[len(v)-1]), len(v))
}

// TestConsensusLatency measures, on four real processes and the same machine, the time from the submission of a transaction to the final
// block which holds it, for Jolteon, MonadBFT and Tendermint, with a one way delay on every link (0, 50 and 150 ms) and with one validator
// stopped (its views time out). It prints what it measured and asserts nothing about speed: the numbers are of one machine, which is loaded
// by other jobs, and the block period of one second is part of every sample. Set E2E_MEASURE=1 (and TEST_MODE=blackbox) to run it.
func TestConsensusLatency(t *testing.T) {
	if os.Getenv("E2E_MEASURE") == "" {
		t.Skip("set E2E_MEASURE=1 to run the latency measurement")
	}
	count := 12
	if s := os.Getenv("E2E_MEASURE_TXS"); s != "" {
		count, _ = strconv.Atoi(s)
	}
	for _, engine := range []string{"jolteon", "monadbft", "tendermint"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nw := newNetwork(t)
			tendermint := engine == "tendermint"
			lat := newLatencyNet(t, nw.nodes, tendermint)
			var genesis, api string
			switch engine {
			case "jolteon":
				genesis, api = writeJolteonGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,jolteon,admin"
			case "monadbft":
				genesis, api = writeMonadGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,monadbft,admin"
			default:
				// the genesis names the proxies, and the nodes keep their own ports
				genesis, api = writeGenesis(t, nw.dir, lat.tendermintNodes(nw.nodes)), "eth,net,web3,personal,tendermint,admin"
			}
			nw.startValidators(genesis, api)
			nodes := nw.nodes
			if !tendermint {
				lat.connect(t, nodes)
			}
			waitForBlock(t, nodes, 3)
			for _, d := range []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond} {
				lat.set(d)
				time.Sleep(3 * time.Second) // what was in flight with the other delay
				samples := measureLatency(t, nodes, count, tendermint)
				t.Logf("MEASURE %-10s one way delay %-6v submit to receipt: %s", engine, d, summarize(samples, func(s latencySample) time.Duration { return s.included }))
				t.Logf("MEASURE %-10s one way delay %-6v submit to final:   %s", engine, d, summarize(samples, func(s latencySample) time.Duration { return s.final }))
			}
			// one validator down: its views time out. Node 0 sends, so the stopped one is the last
			lat.set(50 * time.Millisecond)
			nw.stops[len(nodes)+len(nodes)-1]()
			time.Sleep(5 * time.Second)
			samples := measureLatency(t, nodes[:3], count, tendermint)
			t.Logf("MEASURE %-10s one way delay 50ms, one validator down: submit to receipt: %s", engine, summarize(samples, func(s latencySample) time.Duration { return s.included }))
			t.Logf("MEASURE %-10s one way delay 50ms, one validator down: submit to final:   %s", engine, summarize(samples, func(s latencySample) time.Duration { return s.final }))
		})
	}
}
