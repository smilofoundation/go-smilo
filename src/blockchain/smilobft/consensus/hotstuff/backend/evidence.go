package backend

import (
	"encoding/json"
	"slices"

	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
)

// The evidence the core finds is kept in the chain database, newest last, and read with hotstuff.getEvidence. It is
// bounded, and so is the share of one validator: a faulty one can not push out the evidence against another.
const (
	maxEvidence             = 256
	maxEvidencePerValidator = 16
)

var evidenceKey = []byte("hotstuff-evidence")

// Evidence implements hsCore.Backend.Evidence.
func (sb *Backend) Evidence(e *hsCore.Evidence) {
	sb.evidenceMu.Lock()
	defer sb.evidenceMu.Unlock()
	all, err := sb.readEvidence()
	if err != nil {
		sb.logger.Error("HotStuff: the stored evidence can not be read, it is started again", "err", err)
		all = nil
	}
	same := func(o *hsCore.Evidence) bool {
		return o.Kind == e.Kind && o.Number == e.Number && o.View == e.View && o.Phase == e.Phase && slices.Equal(o.Validators, e.Validators)
	}
	if slices.ContainsFunc(all, same) {
		return
	}
	sb.logger.Error("HotStuff: a validator signed two things where one is allowed (hotstuff.getEvidence)",
		"kind", e.Kind, "number", e.Number, "view", e.View, "phase", e.Phase, "validators", e.Validators)
	all = append(all, e)
	// one which names the same validators alone counts against their share
	count := 0
	for i := len(all) - 1; i >= 0; i-- {
		if !slices.Equal(all[i].Validators, e.Validators) {
			continue
		}
		if count++; count > maxEvidencePerValidator {
			all = slices.Delete(all, i, i+1)
		}
	}
	if len(all) > maxEvidence {
		all = all[len(all)-maxEvidence:]
	}
	data, err := json.Marshal(all)
	if err == nil {
		err = sb.db.Put(evidenceKey, data)
	}
	if err != nil {
		sb.logger.Error("HotStuff: the evidence can not be stored", "err", err)
	}
}

func (sb *Backend) readEvidence() ([]*hsCore.Evidence, error) {
	if ok, err := sb.db.Has(evidenceKey); err != nil || !ok {
		return nil, err
	}
	data, err := sb.db.Get(evidenceKey)
	if err != nil {
		return nil, err
	}
	var all []*hsCore.Evidence
	return all, json.Unmarshal(data, &all)
}
