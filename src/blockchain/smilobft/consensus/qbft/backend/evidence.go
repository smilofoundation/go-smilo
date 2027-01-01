package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
)

// The evidence which this node keeps (core/evidence.go). Each record is under a key of its own in the database of the
// chain: a proposal holds two blocks (up to 20 MiB), and a list in one value would be written again for each record.
// The index is small. A kind has a budget of its own, so that the many small records (a PREPARE or a COMMIT is about
// 200 bytes) are not pushed out by a few big ones, and the other way round, and a validator has a share of a kind: one
// which signs a lot cannot take what the others have. When a kind is full, the record of the validator with the most
// records of it goes, the oldest of them first.
const (
	maxProposalEvidence      = 8
	maxProposalEvidenceBytes = 64 << 20
	maxProposalPerValidator  = 2
	maxVoteEvidence          = 128 // of each of the kinds prepare and commit
	maxVotePerValidator      = 8
)

var (
	evidenceIndexKey  = []byte("qbft-evidence-index")
	evidencePrefix    = []byte("qbft-evidence-")
	errBadEvidence    = errors.New("not evidence")
	errEvidenceHeight = errors.New("the validators of that height are not known yet")
)

// EvidenceSummary is a record of the index: what getEvidence lists. The messages are what getEvidenceById gives.
type EvidenceSummary struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Number    uint64         `json:"number"`
	Round     uint64         `json:"round"`
	Validator common.Address `json:"validator"`
	Digests   [2]common.Hash `json:"digests"`
	Size      int            `json:"size"` // bytes of the two signed messages
}

func idOf(e *qbftCore.Evidence) string {
	return fmt.Sprintf("%s-%d-%d-%s", e.Kind, e.Number, e.Round, e.Validator.Hex())
}

func summaryOf(e *qbftCore.Evidence) EvidenceSummary {
	return EvidenceSummary{ID: idOf(e), Kind: e.Kind, Number: e.Number, Round: e.Round, Validator: e.Validator, Digests: e.Digests, Size: e.Size()}
}

// storedEvidence is the record as it is written: RLP, not JSON, which doubles the size of the messages.
type storedEvidence struct {
	Kind      string
	Number    uint64
	Round     uint64
	Validator common.Address
	Digests   [2]common.Hash
	First     []byte
	Second    []byte
}

// checkEvidence checks a record against the chain of this node: the validators of its height, and for a proposal the
// block before it. A height above the next block is refused: its validators are not known.
func (sb *Backend) checkEvidence(e *qbftCore.Evidence) error {
	if e == nil || sb.blockchain == nil {
		return errBadEvidence
	}
	head := sb.blockchain.CurrentHeader()
	if head == nil || e.Number == 0 || e.Number > head.Number.Uint64()+1 {
		return errEvidenceHeight
	}
	parent := sb.blockchain.GetHeaderByNumber(e.Number - 1)
	if parent == nil {
		return errEvidenceHeight
	}
	h := parent.Hash()
	return e.Check(sb.Validators(e.Number), &h)
}

// maxEvidenceQueueBytes bounds what waits to be checked and written: a record is up to 20 MiB.
const maxEvidenceQueueBytes = 64 << 20

// Evidence implements qbftCore.Backend.Evidence: the record is checked again and kept, by a goroutine which runs while
// there is something in the queue (the core must not wait for a check of two blocks and the disk). A record which comes
// when 64 MiB wait is dropped, and said so in the log.
func (sb *Backend) Evidence(e *qbftCore.Evidence) {
	if e == nil {
		return
	}
	sb.evidenceQueueMu.Lock()
	if sb.evidenceQueueBytes+e.Size() > maxEvidenceQueueBytes {
		sb.evidenceQueueMu.Unlock()
		sb.logger.Error("QBFT: evidence is dropped, the queue is full", "kind", e.Kind, "number", e.Number, "validator", e.Validator)
		return
	}
	sb.evidenceQueue = append(sb.evidenceQueue, e)
	sb.evidenceQueueBytes += e.Size()
	start := !sb.evidenceWorking
	sb.evidenceWorking = true
	sb.evidenceWork.Add(1)
	sb.evidenceQueueMu.Unlock()
	if start {
		go sb.evidenceWorker()
	}
}

func (sb *Backend) evidenceWorker() {
	for {
		sb.evidenceQueueMu.Lock()
		if len(sb.evidenceQueue) == 0 {
			sb.evidenceWorking = false
			sb.evidenceQueueMu.Unlock()
			return
		}
		e := sb.evidenceQueue[0]
		sb.evidenceQueue = sb.evidenceQueue[1:]
		sb.evidenceQueueBytes -= e.Size()
		sb.evidenceQueueMu.Unlock()
		if err := sb.checkEvidence(e); err != nil {
			sb.logger.Error("QBFT: evidence from the core which does not check", "err", err)
		} else if err := sb.storeEvidence(e); err != nil {
			sb.logger.Error("QBFT: the evidence can not be stored", "err", err)
		}
		sb.evidenceWork.Done()
	}
}

func (sb *Backend) storeEvidence(e *qbftCore.Evidence) error {
	sb.evidenceMu.Lock()
	defer sb.evidenceMu.Unlock()
	index, err := sb.readEvidenceIndex()
	if err != nil {
		// the records which the index named are not found any more: they go, or they stay for good
		sb.logger.Error("QBFT: the evidence index can not be read, it is started again", "err", err)
		sb.removeEvidenceRecords()
		index = nil
	}
	sum := summaryOf(e)
	// one record of a kind, a height, a round and a validator, however many messages say it (a signature can be
	// written in more than one way: the messages are not what tells records apart)
	if slices.ContainsFunc(index, func(o EvidenceSummary) bool { return o.ID == sum.ID }) {
		return nil
	}
	data, err := rlp.EncodeToBytes(&storedEvidence{e.Kind, e.Number, e.Round, e.Validator, e.Digests, e.Messages[0], e.Messages[1]})
	if err != nil {
		return err
	}
	if err := sb.db.Put(append(slices.Clone(evidencePrefix), sum.ID...), data); err != nil {
		return err
	}
	sb.logger.Error("QBFT: a validator signed two messages where one is allowed (qbft.getEvidence)",
		"kind", e.Kind, "number", e.Number, "round", e.Round, "validator", e.Validator)
	index = append(index, sum)
	var dropped []EvidenceSummary
	index, dropped = trimEvidence(index, e.Kind)
	// the index first: an entry which names a record that is gone is what a reader trips over, a record which no entry
	// names (after a crash here) is only room, and it is written again, over, when the same record comes
	raw, err := json.Marshal(index)
	if err == nil {
		err = sb.db.Put(evidenceIndexKey, raw)
	}
	if err != nil {
		return err
	}
	for _, d := range dropped {
		if err := sb.db.Delete(append(slices.Clone(evidencePrefix), d.ID...)); err != nil {
			sb.logger.Error("QBFT: old evidence can not be removed", "id", d.ID, "err", err)
		}
	}
	return nil
}

// removeEvidenceRecords removes every record of the database (the index and what it names), after an index which can not be read.
func (sb *Backend) removeEvidenceRecords() {
	it := sb.db.NewIterator(evidencePrefix, nil)
	var keys [][]byte
	for it.Next() {
		keys = append(keys, slices.Clone(it.Key()))
	}
	it.Release()
	for _, k := range keys {
		if err := sb.db.Delete(k); err != nil {
			sb.logger.Error("QBFT: old evidence can not be removed", "key", string(k), "err", err)
		}
	}
}

// trimEvidence keeps a kind within its budget: the share of the validator of the last record first, then the kind as a
// whole, always from the validator with the most records of the kind, the oldest of them (the index is in the order of
// arrival). It gives what is kept and what is dropped.
func trimEvidence(index []EvidenceSummary, kind string) (kept, dropped []EvidenceSummary) {
	maxRecords, maxPer, maxBytes := maxVoteEvidence, maxVotePerValidator, 0
	if kind == qbftCore.EvidenceProposal {
		maxRecords, maxPer, maxBytes = maxProposalEvidence, maxProposalPerValidator, maxProposalEvidenceBytes
	}
	same := func(s EvidenceSummary) bool { return s.Kind == kind }
	drop := func(i int) {
		dropped = append(dropped, index[i])
		index = slices.Delete(index, i, i+1)
	}
	// the one with the most records of the kind: the first among equals is the one whose oldest record is the oldest
	fullest := func() int {
		counts := map[common.Address]int{}
		for _, s := range index {
			if same(s) {
				counts[s.Validator]++
			}
		}
		best, at := 0, -1
		for i, s := range index {
			if same(s) && counts[s.Validator] > best {
				best, at = counts[s.Validator], i
			}
		}
		return at
	}
	total := func() (n, bytes int) {
		for _, s := range index {
			if same(s) {
				n, bytes = n+1, bytes+s.Size
			}
		}
		return
	}
	// the validator of the record which came last keeps its share
	last := index[len(index)-1].Validator
	for {
		n := 0
		first := -1
		for i, s := range index {
			if same(s) && s.Validator == last {
				if first < 0 {
					first = i
				}
				n++
			}
		}
		if n <= maxPer {
			break
		}
		drop(first)
	}
	for {
		n, bytes := total()
		if n <= maxRecords && (maxBytes == 0 || bytes <= maxBytes) {
			break
		}
		// the record which just came is never the first of the fullest validator: it is the last of its own records, and
		// its validator is within its share (above)
		drop(fullest())
	}
	return index, dropped
}

func (sb *Backend) readEvidenceIndex() ([]EvidenceSummary, error) {
	if ok, err := sb.db.Has(evidenceIndexKey); err != nil || !ok {
		return nil, err
	}
	raw, err := sb.db.Get(evidenceIndexKey)
	if err != nil {
		return nil, err
	}
	var index []EvidenceSummary
	return index, json.Unmarshal(raw, &index)
}

func (sb *Backend) readEvidence(id string) (*qbftCore.Evidence, error) {
	data, err := sb.db.Get(append(slices.Clone(evidencePrefix), id...))
	if err != nil {
		return nil, err
	}
	var s storedEvidence
	if err := rlp.DecodeBytes(data, &s); err != nil {
		return nil, err
	}
	e := &qbftCore.Evidence{Kind: s.Kind, Number: s.Number, Round: s.Round, Validator: s.Validator, Digests: s.Digests}
	e.Messages[0], e.Messages[1] = s.First, s.Second
	return e, nil
}
