package backend

import (
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
)

// A node which sees two signed statements of a key for one height and round sends the evidence as a transaction to the staking account,
// from its own account: the proposer of the issue "includes the evidence it knows" (a coalition which would censor it is one of the
// others which sees it and sends it too). The first transaction on the chain punishes the key and pays the reporter; the others are not
// sent once the key is guilty on the chain, and one is sent once.

const (
	evidenceLoopInterval = 2 * time.Second
	// maxEvidenceSent bounds the memory of what was sent (the detector keeps a few hundred at most).
	maxEvidenceSent = 4096
)

// SetEvidenceSender gives the engine the function which sends the data of a transaction to the staking account from the account of the
// node (the node builds, signs and pools it). Without one the evidence is only kept for the RPC, as before.
func (sb *Backend) SetEvidenceSender(send func(data []byte) error) {
	sb.evidenceMu.Lock()
	sb.evidenceSender = send
	sb.evidenceMu.Unlock()
}

// evidenceLoop sends the evidence which the core found until the key is guilty on the chain.
func (sb *Backend) evidenceLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(evidenceLoopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			sb.sendFoundEvidence(sb.Evidence())
		}
	}
}

// sendFoundEvidence sends each piece of evidence once, unless its key is guilty on the chain already; a send which failed is tried at the
// next round.
func (sb *Backend) sendFoundEvidence(found []hexutil.Bytes) {
	sb.evidenceMu.Lock()
	send := sb.evidenceSender
	sb.evidenceMu.Unlock()
	if send == nil || len(found) == 0 || !sb.coreRunning.Load() || sb.blockchain == nil {
		return
	}
	db, _, err := sb.blockchain.StateAt(sb.blockchain.CurrentBlock().Root)
	if err != nil {
		return
	}
	for _, data := range found {
		if len(data) < 2 {
			continue
		}
		ev, err := staking.DecodeEvidence(data[1:])
		if err != nil {
			continue
		}
		key := sealKey(ev.Seal)
		if !sb.claimEvidence(key) {
			continue // a piece for this key was sent (a key is guilty once: the others would revert and cost the gas of the node)
		}
		if sb.guiltyOnChain(db, ev.Seal) {
			continue // somebody was first: stays claimed
		}
		if err := send(data); err != nil {
			sb.logger.Debug("The evidence of an equivocation could not be sent", "seal", ev.Seal, "err", err)
			sb.releaseEvidence(key)
			continue
		}
		sb.logger.Info("The evidence of an equivocation was sent to the staking account", "seal", ev.Seal, "height", ev.A.Height)
	}
}

// sealKey is what the sent evidence is counted by: the key it accuses.
func sealKey(seal common.Address) [32]byte { return crypto.Keccak256Hash(seal.Bytes()) }

// claimEvidence says whether the evidence against the key was not sent yet, and marks it sent (one test and set, so two sends at once of the
// same key are not both made); releaseEvidence undoes it when the send failed.
func (sb *Backend) claimEvidence(key [32]byte) bool {
	sb.evidenceMu.Lock()
	defer sb.evidenceMu.Unlock()
	if _, done := sb.evidenceSent[key]; done {
		return false
	}
	if sb.evidenceSent == nil || len(sb.evidenceSent) >= maxEvidenceSent {
		sb.evidenceSent = map[[32]byte]struct{}{}
	}
	sb.evidenceSent[key] = struct{}{}
	return true
}

func (sb *Backend) releaseEvidence(key [32]byte) {
	sb.evidenceMu.Lock()
	defer sb.evidenceMu.Unlock()
	delete(sb.evidenceSent, key)
}

// guiltyOnChain says whether the key was proved guilty in the state of the head (a test can give another answer).
func (sb *Backend) guiltyOnChain(db *state.StateDB, seal common.Address) bool {
	if sb.guiltyHook != nil {
		return sb.guiltyHook(seal)
	}
	return staking.Guilty(db, seal)
}
