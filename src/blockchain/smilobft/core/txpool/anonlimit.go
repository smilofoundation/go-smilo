package txpool

import (
	"sync"
	"time"

	"go-smilo/src/blockchain/smilobft/params"
)

// The rate limit and the score of a peer for the anonymous operations of a stage B chain (docs/zbft-stage-b.md, "What a flood can and cannot
// do"). A peer can send an operation with the right shape, a sender which can pay and a proof which does not verify; each new one costs the
// node a pairing (3.7 ms for a registration) and no state refuses it before. Two rules bound that, per peer:
//
//   - the rate: each anonymous transaction a peer sends takes a token of its bucket; one which finds the bucket empty is not given to the
//     pool (no state is read, no proof checked), and it is no fault of the peer (honest relays of a pool, fee bumps and duplicates come in
//     bursts);
//   - the score: each proof the pool checked and refused (ErrAnonProof) is a strike; strikes leak at a fixed rate, and a peer above the limit
//     is dropped. An honest peer has the odd one (its head was a block ahead of ours), a flood has many.
//
// There is no bucket for the node as a whole: junk from many peers could then use it up and keep the registrations of the honest ones out,
// which is the censorship the design fears. The bound is per connection: the state of a peer is kept after it is dropped (Keep), so a peer
// which comes back with the same node ID before its strikes have leaked does not start clean, and a peer which comes back with another node
// ID each time is bounded by the inbound limits of the p2p server, not by this score.

// AnonPolicy is the rate and the score. The zero value limits nothing (Enabled false).
type AnonPolicy struct {
	Burst       float64       // tokens of a bucket: the most anonymous transactions a peer can send at once
	PerSecond   float64       // tokens a bucket gets each second
	StrikeLimit float64       // strikes above which a peer is dropped
	StrikeLeak  float64       // strikes which go each second
	Keep        time.Duration // how long the state of a peer is kept after the last use
	MaxPeers    int           // the most peers kept (the oldest go first)
}

// Enabled says whether the policy limits anything.
func (p AnonPolicy) Enabled() bool { return p.Burst > 0 && p.PerSecond > 0 && p.StrikeLimit > 0 }

// AnonPolicyOf is the policy for a pool which keeps lanes of registers and others per block: the burst is a whole pool of operations (four
// blocks of each lane) twice, and never less than 256, so that a node which syncs the pool of a peer is never limited; the rate is twice a
// full block of both lanes a second (a block takes at least a second). The score: 32 strikes, one leaks each second (a pairing of a proof
// costs about 4 ms, so a peer costs the node about 0.13 s before it is dropped, and one a second afterwards).
func AnonPolicyOf(registers, others uint64) AnonPolicy {
	lanes := float64(registers + others)
	burst := 2 * 4 * lanes
	if burst < 256 {
		burst = 256
	}
	return AnonPolicy{Burst: burst, PerSecond: 2 * lanes, StrikeLimit: 32, StrikeLeak: 1, Keep: 5 * time.Minute, MaxPeers: 1024}
}

type anonPeer struct {
	tokens  float64
	strikes float64
	at      time.Time
}

// AnonLimiter keeps the bucket and the strikes of each peer. It is safe for concurrent use, and holds no lock while a caller works.
type AnonLimiter struct {
	policy AnonPolicy
	now    func() time.Time

	mu    sync.Mutex
	peers map[string]*anonPeer
}

// NewAnonLimiter makes a limiter. now is the clock (time.Now, or a simulated one in tests). It returns nil for a policy which is not enabled;
// every method of a nil limiter lets everything through, so a chain without stage B pays nothing.
func NewAnonLimiter(policy AnonPolicy, now func() time.Time) *AnonLimiter {
	if !policy.Enabled() {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &AnonLimiter{policy: policy, now: now, peers: make(map[string]*anonPeer)}
}

// peer gives the state of a peer brought up to now (the lock is held). A peer not seen since Keep starts clean.
func (l *AnonLimiter) peer(id string, now time.Time) *anonPeer {
	p, ok := l.peers[id]
	if !ok || (l.policy.Keep > 0 && now.Sub(p.at) > l.policy.Keep) {
		if !ok && l.policy.MaxPeers > 0 && len(l.peers) >= l.policy.MaxPeers {
			l.evict(now)
		}
		p = &anonPeer{tokens: l.policy.Burst, at: now}
		l.peers[id] = p
		return p
	}
	if dt := now.Sub(p.at).Seconds(); dt > 0 {
		p.tokens += dt * l.policy.PerSecond
		if p.tokens > l.policy.Burst {
			p.tokens = l.policy.Burst
		}
		p.strikes -= dt * l.policy.StrikeLeak
		if p.strikes < 0 {
			p.strikes = 0
		}
		p.at = now
	}
	return p
}

// evict makes room: it drops the peers not used for Keep and, if that is not enough, the one used longest ago.
func (l *AnonLimiter) evict(now time.Time) {
	var oldest string
	var oldestAt time.Time
	for id, p := range l.peers {
		if l.policy.Keep > 0 && now.Sub(p.at) > l.policy.Keep {
			delete(l.peers, id)
			continue
		}
		if oldest == "" || p.at.Before(oldestAt) {
			oldest, oldestAt = id, p.at
		}
	}
	if len(l.peers) >= l.policy.MaxPeers && oldest != "" {
		delete(l.peers, oldest)
	}
}

// Take spends one token of the peer: false when its bucket is empty (the transaction is not for the pool).
func (l *AnonLimiter) Take(id string) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.peer(id, l.now())
	if p.tokens < 1 {
		return false
	}
	p.tokens--
	return true
}

// Strike adds n strikes to the peer and says whether it is now over the limit (and is to be dropped).
func (l *AnonLimiter) Strike(id string, n int) (drop bool) {
	if l == nil || n <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.peer(id, l.now())
	p.strikes += float64(n)
	return p.strikes > l.policy.StrikeLimit
}

// Over says whether the peer is over the limit now (its strikes, leaked up to now, are above it): a peer which came back before its strikes
// leaked is not served an anonymous operation at all.
func (l *AnonLimiter) Over(id string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.peers[id]; !ok {
		return false
	}
	return l.peer(id, l.now()).strikes > l.policy.StrikeLimit
}

// AnonLimiterFor is the limiter of a chain: only a stage B chain has one, with the policy of its lanes. nil for any other.
func AnonLimiterFor(cfg *params.ChainConfig) *AnonLimiter {
	if cfg == nil || cfg.ZBFT == nil || cfg.ZBFT.StageB == nil {
		return nil
	}
	b := cfg.ZBFT.StageB
	return NewAnonLimiter(AnonPolicyOf(b.AnonRegistersOrDefault(), b.AnonOtherOrDefault()), nil)
}

// Len is the number of peers the limiter keeps (for tests and metrics).
func (l *AnonLimiter) Len() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.peers)
}
