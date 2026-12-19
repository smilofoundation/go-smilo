package core

import (
	"bytes"
	"sort"

	"github.com/ethereum/go-ethereum/common"
)

// maxRoundChangesPerSender is how many ROUND-CHANGE messages of one height are kept for one validator.
const maxRoundChangesPerSender = 8

// rcEntry is a ROUND-CHANGE message which passed the checks: the signed message as it goes into the justification of a
// PRE-PREPARE, without its block, and with or without its proof; and its decoded payload, with the block.
type rcEntry struct {
	bare   []byte
	proved []byte
	sender common.Address
	rc     *roundChangeMsg
}

func newRCEntry(msg *message, rc *roundChangeMsg) (*rcEntry, error) {
	stripped := *msg
	stripped.Block = nil
	proved, err := stripped.Payload()
	if err != nil {
		return nil, err
	}
	stripped.Proof = nil
	bare, err := stripped.Payload()
	if err != nil {
		return nil, err
	}
	return &rcEntry{bare: bare, proved: proved, sender: msg.Address, rc: rc}, nil
}

// roundChangeSet holds the ROUND-CHANGE messages of one height by round and sender. One validator has one message per
// round.
type roundChangeSet struct {
	byRound map[uint64]map[common.Address]*rcEntry
}

func newRoundChangeSet() *roundChangeSet {
	return &roundChangeSet{byRound: make(map[uint64]map[common.Address]*rcEntry)}
}

// add keeps the first message of a sender for a round: a second one is the same validator again, and a different one
// would be an equivocation which counts once.
func (s *roundChangeSet) add(round uint64, e *rcEntry) {
	m := s.byRound[round]
	if m == nil {
		m = make(map[common.Address]*rcEntry)
		s.byRound[round] = m
	}
	if _, ok := m[e.sender]; ok {
		return
	}
	m[e.sender] = e
	// A validator keeps at most maxRoundChangesPerSender messages: the highest rounds. An honest one has one for each
	// round it entered, and only the last ones matter. A Byzantine one cannot fill the memory of the others with the
	// blocks which its messages carry, whatever rounds it names.
	rounds := make([]uint64, 0, maxRoundChangesPerSender+1)
	for r, set := range s.byRound {
		if _, ok := set[e.sender]; ok {
			rounds = append(rounds, r)
		}
	}
	if len(rounds) > maxRoundChangesPerSender {
		sort.Slice(rounds, func(i, j int) bool { return rounds[i] < rounds[j] })
		for _, r := range rounds[:len(rounds)-maxRoundChangesPerSender] {
			delete(s.byRound[r], e.sender)
			if len(s.byRound[r]) == 0 {
				delete(s.byRound, r)
			}
		}
	}
}

// has tells whether the sender has a message for the round.
func (s *roundChangeSet) has(round uint64, sender common.Address) bool {
	_, ok := s.byRound[round][sender]
	return ok
}

// count is the number of validators with a message for the round.
func (s *roundChangeSet) count(round uint64) int { return len(s.byRound[round]) }

// higherSenders is the number of distinct validators with a message for a round above the given one.
func (s *roundChangeSet) higherSenders(round uint64) int {
	senders := make(map[common.Address]struct{})
	for r, m := range s.byRound {
		if r > round {
			for a := range m {
				senders[a] = struct{}{}
			}
		}
	}
	return len(senders)
}

// minHigherRound is the smallest round above the given one which has a message, or the given round when there is none.
func (s *roundChangeSet) minHigherRound(round uint64) uint64 {
	min, found := round, false
	for r, m := range s.byRound {
		if r > round && len(m) > 0 && (!found || r < min) {
			min, found = r, true
		}
	}
	return min
}

// maxRoundWithQuorum is the highest round which has at least q messages, and whether there is one.
func (s *roundChangeSet) maxRoundWithQuorum(q int) (uint64, bool) {
	var max uint64
	found := false
	for r, m := range s.byRound {
		if len(m) >= q && (!found || r > max) {
			max, found = r, true
		}
	}
	return max, found
}

// entries lists the messages of a round ordered by sender, so every node builds the same justification.
func (s *roundChangeSet) entries(round uint64) []*rcEntry {
	m := s.byRound[round]
	list := make([]*rcEntry, 0, len(m))
	for _, e := range m {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return bytes.Compare(list[i].sender[:], list[j].sender[:]) < 0 })
	return list
}

// highestPrepared is the message of the round which proves the highest prepared round, nil when none of them did.
// Equal rounds are decided by the order of the senders.
func (s *roundChangeSet) highestPrepared(round uint64) *rcEntry {
	var best *rcEntry
	for _, e := range s.entries(round) {
		if e.rc.Prepared && (best == nil || e.rc.PreparedRound.Cmp(best.rc.PreparedRound) > 0) {
			best = e
		}
	}
	return best
}

// dropBelow forgets the rounds under the given one.
func (s *roundChangeSet) dropBelow(round uint64) {
	for r := range s.byRound {
		if r < round {
			delete(s.byRound, r)
		}
	}
}
