package backend

import (
	"errors"
	"math/big"
	"sort"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	engineCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/faults"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The rules of the paper (staking/faults.go, issue 252). On a chain with slash-rule-bps the node keeps the consensus messages of the last
// AccountabilityRange heights (the store has a limit for each round), runs the rule engine over the heights which are delta blocks old, and
// sends the proofs it finds to the staking account (operation 0x06) from its account: a proof of a fault, or an accusation. The accused
// answers: each block the node looks at the accusations of its own term keys and sends the proof of innocence which its store holds. An
// accusation which is not answered is punished by the chain when its window ends.
//
// On a stage A chain only a staker can report (the chain refuses the others): the account of the node has to be one. On a stage B chain
// (operation 0x16) any account can: the account of the node pays the gas, and the bond of an accusation (report-bond), which comes back
// with the reward when the accused does not answer.

const (
	rulesLoopInterval = 2 * time.Second
	maxRuleSent       = 4096
	// maxAccusationsPerHeight bounds the accusations a node makes against one key for one height (the rule engine can find several).
	maxAccusationsPerHeight = 4
	// maxScanHeights bounds the heights a node looks at in one pass (it catches up after a stop in several passes).
	maxScanHeights = 64
	// maxSendsPerPass bounds the proofs a node sends in one pass (each costs every node a verification, whether it is accepted or not).
	maxSendsPerPass = 16
	// maxRuleRound is the highest round whose messages are kept for the rules (a round is a timeout: tens of them are a halted chain).
	maxRuleRound = staking.MaxAccusedRound
)

var errNoProofData = errors.New("zbft: the node has no data for the proof")

// recordForRules keeps a consensus message for the rule engine and the innocence proofs: only on a chain which enforces the rules, only the
// messages of the range of heights, and the store bounds what it keeps for a round.
func (sb *Backend) recordForRules(m message.Msg) {
	if m == nil || !sb.rules.Load() || sb.MsgStore == nil || sb.blockchain == nil {
		return
	}
	switch m.(type) {
	case *message.Propose, *message.Prevote, *message.Precommit:
	default:
		return
	}
	if m.R() < 0 || m.R() > maxRuleRound || m.H() == 0 {
		return // rounds above maxRuleRound are not kept (a member could fill the memory with them); the store panics above MaxRound
	}
	head := sb.blockchain.CurrentBlock().Number.Uint64()
	if m.H()+sb.keepHeights() <= head {
		return // out of the range: it can not be accused or answered any more
	}
	if err := sb.MsgStore.Save(m); err != nil && !errors.Is(err, engineCore.ErrRoundFull) {
		sb.logger.Debug("Could not keep a message for the rules", "height", m.H(), "err", err)
	}
}

func (sb *Backend) rulesLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(rulesLoopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			sb.runRules()
		}
	}
}

// runRules is one pass: the rule engine over the heights which are old enough, the answers to the accusations of the keys of the node, the
// store cleaned of the heights out of the range.
func (sb *Backend) runRules() {
	sb.evidenceMu.Lock()
	send := sb.evidenceSender
	sb.evidenceMu.Unlock()
	if !sb.coreRunning.Load() || sb.blockchain == nil || sb.zbft == nil || !sb.rules.Load() {
		return
	}
	head := sb.blockchain.CurrentBlock()
	h := head.Number.Uint64()
	_, rng, delta := sb.zbft.Accountability()
	if keep := sb.keepHeights(); h > keep {
		sb.MsgStore.DeleteOlds(h - keep)
	}
	if send == nil {
		return
	}
	db, _, err := sb.blockchain.StateAt(head.Root)
	if err != nil {
		return
	}
	sp := sb.stakingParams()
	sb.sentInPass = 0
	sb.scanHeights(db, sp, h, rng, delta, send)
	sb.answerAccusations(db, sp, h, send)
}

// scanHeights runs the rule engine over the heights after the last one it looked at, up to delta blocks before the head: the messages of
// a height are all in by then. It does not look at the heights before the first one the store has (a node which starts would find
// the faults of what it did not see).
func (sb *Backend) scanHeights(db *state.StateDB, sp *staking.Params, head, rng, delta uint64, send func([]byte) error) {
	if head <= delta+1 {
		return
	}
	last := head - delta - 1 // the newest height which is old enough (the proofs are checked at an age of more than delta)
	first := sb.ruleScanned + 1
	if low := sb.MsgStore.FirstHeightBuffered(); low != 0 && first <= low {
		first = low + 1
	}
	if oldest := head - rng*3/4; head > rng*3/4 && first < oldest {
		first = oldest // an older message can not be accused any more
	}
	if first > last {
		return
	}
	if last-first+1 > maxScanHeights {
		first = last - maxScanHeights + 1
	}
	for height := first; height <= last; height++ {
		if sb.sentInPass >= maxSendsPerPass {
			return // the rest is for the next pass: what was found there is not lost, the heights are looked at again
		}
		sb.scanHeight(db, sp, height, send)
		if sb.holdForRetry(height) {
			return // a proof could not be sent: the height is looked at again in the next pass (a few times), not given up on
		}
		if sb.sentInPass >= maxSendsPerPass {
			return // this height is looked at again (what was sent is claimed and not sent twice)
		}
		sb.ruleScanned = height
	}
}

func (sb *Backend) scanHeight(db *state.StateDB, sp *staking.Params, height uint64, send func([]byte) error) {
	if sp.RecoveryEpoch(sp.EpochOf(height)) {
		return
	}
	committee, err := sb.CommitteeByHeight(height)
	if err != nil || committee == nil || committee.Len() == 0 {
		return
	}
	quorum := bft.Quorum(committee.TotalVotingPower())
	committed := func(hash common.Hash, h uint64) bool {
		hd := sb.blockchain.GetHeaderByNumber(h)
		return hd != nil && hd.Hash() == hash
	}
	proofs := faults.RunRules(sb.MsgStore, height, quorum, committee, sb.logger, faults.WithCommitted(committed))
	accused := make(map[common.Address]int)
	self := sb.Address()
	for _, proof := range proofs {
		if proof.OffenderIndex < 0 || proof.OffenderIndex >= committee.Len() {
			continue
		}
		offender := committee.Members[proof.OffenderIndex].Address
		if offender == self || sb.isOwnSeal(offender) {
			sb.logger.Warn("The rule engine found a fault of this node: check the setup (two nodes with the same keys?)", "rule", proof.Rule, "height", height)
			continue
		}
		if staking.Guilty(db, offender) {
			continue
		}
		if proof.Type == rules.Accusation {
			if _, open := staking.OpenAccusation(db, sp, offender); open || accused[offender] >= maxAccusationsPerHeight {
				continue
			}
			accused[offender]++
		}
		key := ruleKey(proof, offender)
		if sb.sentInPass >= maxSendsPerPass || !sb.claimRule(key) {
			continue
		}
		sb.sentInPass++
		if err := sb.sendProof(proof, committee, send); err != nil {
			if sp.StageB {
				// the etherbase has to be unlocked and hold the gas and, for an accusation, the bond
				sb.logger.Warn("A proof of the rules could not be sent", "rule", proof.Rule, "offender", offender, "err", err)
			} else {
				sb.logger.Debug("A proof of the rules could not be sent", "rule", proof.Rule, "offender", offender, "err", err)
			}
			sb.releaseRule(key)
			sb.sendFailed = true
			continue
		}
		sb.logger.Info("A proof of the rules was sent to the staking account", "type", proof.Type, "rule", proof.Rule, "offender", offender, "height", height)
	}
}

// maxSendRetries is how many passes in a row a height is looked at again after a proof of it could not be sent: the account of the node
// may be locked or short of coin for a while (a stage B accusation needs its bond); a proof which can never be sent must not stop the engine.
const maxSendRetries = 5

// holdForRetry says whether the height is to be looked at again: a proof of it failed to be sent, and not too many passes did already.
func (sb *Backend) holdForRetry(height uint64) bool {
	if !sb.sendFailed {
		sb.failHeight, sb.failCount = 0, 0
		return false
	}
	sb.sendFailed = false
	if sb.failHeight != height {
		sb.failHeight, sb.failCount = height, 0
	}
	sb.failCount++
	return sb.failCount < maxSendRetries
}

// sendProof sends a proof as an operation 0x06: the committee of the height (its ordered seal addresses) and the proof.
func (sb *Backend) sendProof(proof *rules.Proof, committee *types.Committee, send func([]byte) error) error {
	raw, err := rules.EncodeProof(proof)
	if err != nil {
		return err
	}
	seals := make([]common.Address, committee.Len())
	for i := range committee.Members {
		seals[i] = committee.Members[i].Address
	}
	data, err := staking.EncodeFaultReport(&staking.FaultReport{Seals: seals, Proof: raw})
	if err != nil {
		return err
	}
	return send(append([]byte{0x06}, data...))
}

// ruleKey is what a sent proof is counted by: who it accuses, the rule, the type and the message.
func ruleKey(p *rules.Proof, offender common.Address) [32]byte {
	return crypto.Keccak256Hash(offender.Bytes(), []byte{byte(p.Type), byte(p.Rule)}, p.Message.Hash().Bytes())
}

func (sb *Backend) claimRule(key [32]byte) bool {
	sb.ruleMu.Lock()
	defer sb.ruleMu.Unlock()
	if _, done := sb.ruleSent[key]; done {
		return false
	}
	if sb.ruleSent == nil || len(sb.ruleSent) >= maxRuleSent {
		sb.ruleSent = map[[32]byte]struct{}{}
	}
	sb.ruleSent[key] = struct{}{}
	return true
}

func (sb *Backend) releaseRule(key [32]byte) {
	sb.ruleMu.Lock()
	defer sb.ruleMu.Unlock()
	delete(sb.ruleSent, key)
}

// ownSeals are the seal addresses of the term keys the node holds (and its current one).
func (sb *Backend) ownSeals() []common.Address {
	sb.keyMu.RLock()
	defer sb.keyMu.RUnlock()
	seals := []common.Address{sb.address}
	terms := make([]uint64, 0, len(sb.termKeys))
	for t := range sb.termKeys {
		terms = append(terms, t)
	}
	sort.Slice(terms, func(i, j int) bool { return terms[i] < terms[j] })
	for _, t := range terms {
		seals = append(seals, crypto.PubkeyToAddress(sb.termKeys[t].seal.PublicKey))
	}
	return seals
}

func (sb *Backend) isOwnSeal(a common.Address) bool {
	for _, s := range sb.ownSeals() {
		if s == a {
			return true
		}
	}
	return false
}

// answerResend is the blocks after which an innocence proof which was sent and is still not on the chain is sent again.
const answerResend = 4

// answerAccusations sends the proof of innocence for each open accusation against a key of the node. An accusation is answered once; if it
// is still open some blocks after the proof was sent (the transaction was dropped, or it did not run), the proof is sent again until the
// window is over. The same message accused again is another accusation (another report block): it is answered again.
func (sb *Backend) answerAccusations(db *state.StateDB, sp *staking.Params, head uint64, send func([]byte) error) {
	for _, seal := range sb.ownSeals() {
		acc, open := staking.OpenAccusation(db, sp, seal)
		if !open || head > acc.DueAtOrAfter {
			continue
		}
		key := crypto.Keccak256Hash(seal.Bytes(), []byte("innocence"), acc.Statement.Bytes(), new(big.Int).SetUint64(acc.Reported).Bytes())
		if !sb.claimAnswer(key, head) {
			continue
		}
		if err := sb.answer(acc, seal, send); err != nil {
			if sp.StageB {
				// an accusation which is not answered costs the seat slash-rule-bps of its balance: the etherbase has to be unlocked and hold the gas
				sb.logger.Warn("The node can not answer an accusation of one of its keys", "seal", seal, "rule", acc.Rule, "height", acc.Height, "due", acc.DueAtOrAfter, "err", err)
			} else {
				sb.logger.Debug("The node can not answer an accusation of one of its keys", "seal", seal, "rule", acc.Rule, "height", acc.Height, "err", err)
			}
			sb.releaseAnswer(key)
			continue
		}
		sb.logger.Info("The proof of innocence was sent to the staking account", "seal", seal, "rule", acc.Rule, "height", acc.Height)
	}
}

// claimAnswer says whether the answer for the key is to be sent now: not sent yet, or sent answerResend blocks ago or more.
func (sb *Backend) claimAnswer(key [32]byte, head uint64) bool {
	sb.ruleMu.Lock()
	defer sb.ruleMu.Unlock()
	if at, done := sb.answerSent[key]; done && head < at+answerResend {
		return false
	}
	if sb.answerSent == nil || len(sb.answerSent) >= maxRuleSent {
		sb.answerSent = map[[32]byte]uint64{}
	}
	sb.answerSent[key] = head
	return true
}

func (sb *Backend) releaseAnswer(key [32]byte) {
	sb.ruleMu.Lock()
	defer sb.ruleMu.Unlock()
	delete(sb.answerSent, key)
}

// answer builds the proof of innocence of the accusation from the store and sends it.
func (sb *Backend) answer(acc *staking.Accusation, seal common.Address, send func([]byte) error) error {
	committee, err := sb.CommitteeByHeight(acc.Height)
	if err != nil || committee == nil {
		return errNoProofData
	}
	idx := -1
	for i := range committee.Members {
		if committee.Members[i].Address == seal {
			idx = i
		}
	}
	if idx < 0 {
		return errNoProofData
	}
	msg := sb.findStatement(acc.Height, acc.Statement, idx)
	if msg == nil {
		return errNoProofData
	}
	proof, err := faults.InnocenceProof(sb.MsgStore, &rules.Proof{Type: rules.Accusation, Rule: acc.Rule, Message: msg, OffenderIndex: idx}, committee)
	if err != nil {
		return err
	}
	return sb.sendProof(proof, committee, send)
}

// findStatement is a message of the store which carries the statement the accused made (the aggregate of the accuser is not in this
// store, the votes of the accused are): the one of the fewest signers which has the accused among them. A proposal is a light one.
func (sb *Backend) findStatement(height uint64, statement common.Hash, offender int) message.Msg {
	var best message.Msg
	bestLen := 0
	consider := func(m message.Msg, signers int) {
		if best == nil || signers < bestLen {
			best, bestLen = m, signers
		}
	}
	for _, m := range sb.MsgStore.GetPrevotes(height, func(m *message.Prevote) bool {
		return m.Signers().Contains(offender) && rules.Statement(m) == statement
	}) {
		consider(m, m.Signers().Len())
	}
	for _, m := range sb.MsgStore.GetPrecommits(height, func(m *message.Precommit) bool {
		return m.Signers().Contains(offender) && rules.Statement(m) == statement
	}) {
		consider(m, m.Signers().Len())
	}
	if best != nil {
		return best
	}
	for _, m := range sb.MsgStore.GetProposals(height, func(m *message.Propose) bool {
		return rules.Statement(message.NewLightProposal(m)) == statement
	}) {
		return message.NewLightProposal(m)
	}
	return nil
}
