// Package relay is the gate of the validators of the chained engines (chainedhotstuff, jolteon, fasthotstuff, monadbft)
// which pass messages on: the validators of a network need not all be peers of each other.
//
// A validator which passes a message on does it for a message it has checked (a signature of a validator, a certificate),
// once, for the rounds near its own, and never more than a few times for one signer in one round. The gate holds that
// bookkeeping; what is passed on, and to whom, is the business of the engine. A gate is not safe for concurrent use: the
// core calls it with its lock held.
package relay

import (
	"time"

	"github.com/ethereum/go-ethereum/common"
)

const (
	// Window is how many rounds above its own a validator passes a message on.
	Window = 8
	// PerSigner is how many different messages of one kind and one signer a validator passes on for a round: a timeout
	// is sent again with a better certificate, so more than one is legal, but a faulty validator which signs many must not
	// make the others multiply them.
	PerSigner = 64
	// MaxEntries bounds the table of what was passed on.
	MaxEntries = 8192
	// MaxBytes is how many bytes a validator passes on for one signer, one kind of message and one round: a proposal is a block of
	// up to 9 MiB, and a faulty leader which signs many of them must not fill the queues of everybody who relays them. The budget is
	// not shared with the others, or one faulty leader would stop the votes and the timeouts of its round from being passed on.
	MaxBytes = 32 << 20
)

type signerKey struct {
	signer common.Address
	code   uint8
	round  uint64
}

type entry struct {
	round uint64
	at    time.Time
}

// Gate decides what is passed on.
type Gate struct {
	// Again is how long a message which was passed on is held back: the same message is sent again by a validator which
	// timed out again (a link was down), and it is passed on again after this time. Zero: never again in the round.
	Again   time.Duration
	passed  map[common.Hash]entry
	signers map[signerKey]int
	bytes   map[signerKey]int
	pruned  uint64 // the round the table was pruned for
}

// New makes a gate which passes the same message on again after again.
func New(again time.Duration) *Gate {
	return &Gate{Again: again, passed: map[common.Hash]entry{}, signers: map[signerKey]int{}, bytes: map[signerKey]int{}}
}

// InWindow tells whether a message of the round is of use to a validator in the current round: the one before it, and a few ahead.
// It is the first check of Allow, for the callers which have an expensive check of their own to do before it.
func (g *Gate) InWindow(round, current uint64) bool {
	return round+1 >= current && round <= current+Window
}

// Allow tells whether a message of the signer, of this kind, of this round, of this size, with this hash, is passed on by a validator which
// is in the round current at time now; it notes it when it is.
func (g *Gate) Allow(signer common.Address, code uint8, round, current uint64, size int, hash common.Hash, now time.Time) bool {
	if g == nil {
		return false
	}
	if current != g.pruned {
		g.Prune(current)
		g.pruned = current
	}
	// the rounds a message of which is of use: the one before the current one, and a few ahead
	if round+1 < current || round > current+Window {
		return false
	}
	e, known := g.passed[hash]
	if known && (g.Again <= 0 || now.Sub(e.at) < g.Again) {
		return false
	}
	// only a message not passed on before counts against the signer: the same one again (after Again) is a validator which
	// sends again because a link was down, and a chain which waits for it must not be stopped by the count
	key := signerKey{signer, code, round}
	// a message which no validator signed (a certificate, an answer) has the zero signer: what a faulty validator can put together
	// out of real signatures is not a count against the one which needs it, so only the bytes are bounded
	if !known && signer != (common.Address{}) && g.signers[key] >= PerSigner {
		return false
	}
	if g.bytes[key]+size > MaxBytes {
		return false
	}
	if !known && len(g.passed) >= MaxEntries {
		g.Prune(current)
		if len(g.passed) >= MaxEntries {
			return false
		}
	}
	if !known {
		g.signers[key]++
	}
	g.bytes[key] += size
	g.passed[hash] = entry{round: round, at: now}
	return true
}

// Prune forgets the rounds which are too old to be passed on any more.
func (g *Gate) Prune(current uint64) {
	if g == nil {
		return
	}
	for h, e := range g.passed {
		if e.round+1 < current {
			delete(g.passed, h)
		}
	}
	for k := range g.signers {
		if k.round+1 < current {
			delete(g.signers, k)
		}
	}
	for k := range g.bytes {
		if k.round+1 < current {
			delete(g.bytes, k)
		}
	}
}

// Len is the number of messages the gate remembers.
func (g *Gate) Len() int {
	if g == nil {
		return 0
	}
	return len(g.passed)
}
