package faults

import (
	"bytes"
	"math"
	"math/big"
	"sort"
	"sync"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
)

// Option changes how RunRules runs.
type Option func(*ruleEngine)

// WithCommitted gives the engine a way to know whether a block of the chain has the hash at the height. An accusation about a value which got
// committed is not made (the fact that the value was committed does not rule out a fault, it only says that if there was one, it was in line
// with the decision of the network: it reduces the accusations a node makes and so the spam). Without it no value is taken as committed.
func WithCommitted(committed func(hash common.Hash, height uint64) bool) Option {
	return func(e *ruleEngine) { e.committed = committed }
}

type ruleEngine struct {
	msgStore  Store
	committed func(hash common.Hash, height uint64) bool
	logger    log.Logger
}

func (e *ruleEngine) isCommitted(hash common.Hash, height uint64) bool {
	return e.committed != nil && e.committed(hash, height)
}

// RunRules runs the rules of the paper over the messages of the height and returns the proofs (misbehaviours and accusations). The committee
// is the one of the height, the quorum the one of its voting power. The result is deterministic: it is sorted by the rule, the index of the
// offender, the type and the hash of the message of the proof.
func RunRules(src Store, height uint64, quorum *big.Int, committee *types.Committee, logger log.Logger, opts ...Option) []*rules.Proof {
	if logger == nil {
		logger = log.Root()
	}
	e := &ruleEngine{msgStore: src, logger: logger}
	for _, o := range opts {
		o(e)
	}
	return e.runRulesOverHeight(height, quorum, committee)
}

func (e *ruleEngine) runRulesOverHeight(height uint64, quorum *big.Int, committee *types.Committee) []*rules.Proof {
	// Rules read right to left (find the right and look for the left)
	//
	// Rules should be evaluated such that we check all possible instances and if we can't find a single instance that
	// passes then we consider the rule failed.
	//
	// There are 2 types of provable misbehaviour.
	// 1. Conflicting messages from a single participant
	// 2. A message that conflicts with a quorum of prevotes.
	// (precommit for differing value in same round as the prevotes or proposal for an
	// old value where in each prior round we can see a quorum of precommits for a distinct value.)

	// In this rule engine context, the symbol `pi` stands for a consensus participant with unique identity `i`.
	var results [4][]*rules.Proof
	wg := &sync.WaitGroup{}
	wg.Add(4)
	go func() {
		defer wg.Done()
		results[0] = e.newProposalsAccountabilityCheck(height)
	}()
	go func() {
		defer wg.Done()
		results[1] = e.oldProposalsAccountabilityCheck(height, quorum)
	}()
	go func() {
		defer wg.Done()
		results[2] = e.prevotesAccountabilityCheck(height, quorum, committee)
	}()
	go func() {
		defer wg.Done()
		results[3] = e.precommitsAccountabilityCheck(height, quorum, committee)
	}()
	wg.Wait()

	var proofs []*rules.Proof
	for _, r := range results {
		proofs = append(proofs, r...)
	}
	sortProofs(proofs)
	return proofs
}

// sortProofs orders the proofs by (rule, offender index, type, hash of the message). The sort is stable and the checks return their proofs in
// a fixed order, so equal keys keep a fixed order too.
func sortProofs(proofs []*rules.Proof) {
	sort.SliceStable(proofs, func(i, j int) bool {
		a, b := proofs[i], proofs[j]
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.OffenderIndex != b.OffenderIndex {
			return a.OffenderIndex < b.OffenderIndex
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		ha, hb := a.Message.Hash(), b.Message.Hash()
		return bytes.Compare(ha[:], hb[:]) < 0
	})
}

func (e *ruleEngine) newProposalsAccountabilityCheck(height uint64) (proofs []*rules.Proof) {
	// ------------New Proposal------------
	// PN:  (Mr′<r,PC|pi)∗ <--- (Mr,P|pi)
	// PN1: [nil ∨ ⊥] <--- [V]
	//
	// Since the message pattern for PN includes only messages sent by pi, we cannot raise an accusation. pi could easily
	// forge nil precommits to use as innocence proof. We can only raise a misbehaviour. If any of the precommits sent by
	// pi in rounds r' < r is for a non-nil value then we have proof of misbehaviour.

	proposalsNew := e.msgStore.GetProposals(height, func(m *message.Propose) bool {
		return m.ValidRound() == -1
	})

	for _, proposal := range proposalsNew {
		signerIndex := proposal.SignerIndex()

		// Skip if proposal is equivocated
		proposalsForR := e.msgStore.GetProposals(height, func(m *message.Propose) bool {
			return m.R() == proposal.R() && m.SignerIndex() == signerIndex && (m.Value() != proposal.Value() || m.ValidRound() != proposal.ValidRound())
		})
		if len(proposalsForR) > 0 {
			continue
		}

		// check all precommits for previous rounds from this signer are nil
		precommits := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
			return m.R() < proposal.R() && m.Value() != cmn.NilValue && m.Signers().Contains(signerIndex)
		})

		if len(precommits) != 0 {
			proof := &rules.Proof{
				Type:          rules.Misbehaviour,
				Rule:          rules.PN,
				Evidences:     []message.Msg{precommits[0]},
				Message:       message.NewLightProposal(proposal),
				OffenderIndex: signerIndex,
			}
			proofs = append(proofs, proof)
			e.logger.Info("Misbehaviour detected", "rule", "PN", "incriminated", proposal.Signer())
		}
	}
	return proofs
}

func (e *ruleEngine) oldProposalsAccountabilityCheck(height uint64, quorum *big.Int) (proofs []*rules.Proof) {
	// ------------Old Proposal------------
	// PO: (Mr′<r,PV) ∧ (Mr′,PC|pi) ∧ (Mr′<r′′<r,P C|pi)∗ <--- (Mr,P|pi)
	// PO1: [#(Mr′,PV|V) ≥ 2f+ 1] ∧ [nil ∨ V ∨ ⊥] ∧ [nil ∨ ⊥] <--- [V]

	proposalsOld := e.msgStore.GetProposals(height, func(m *message.Propose) bool {
		return m.ValidRound() > -1
	})

oldProposalLoop:
	for _, proposal := range proposalsOld {
		// Check that in the valid round we see a quorum of prevotes and that there is no precommit at all or a
		// precommit for v or nil.

		signer := proposal.Signer()
		signerIndex := proposal.SignerIndex()
		validRound := proposal.ValidRound()

		// Skip if proposal is equivocated
		proposalsForR := e.msgStore.GetProposals(height, func(m *message.Propose) bool {
			return m.R() == proposal.R() && m.SignerIndex() == signerIndex && (m.Value() != proposal.Value() || m.ValidRound() != validRound)
		})
		if len(proposalsForR) > 0 {
			continue oldProposalLoop
		}

		// Is there a precommit for a value other than nil or the proposed value by the current proposer in the valid
		// round? If there is, the proposer has proposed a value for which it is not locked on, thus a Proof of
		// misbehaviour can be generated.
		precommitsFromPiInVR := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
			return m.R() == validRound && m.Value() != cmn.NilValue && m.Value() != proposal.Value() && m.Signers().Contains(signerIndex)
		})
		if len(precommitsFromPiInVR) > 0 {
			proofs = append(proofs, &rules.Proof{
				Type:          rules.Misbehaviour,
				Rule:          rules.PO,
				Evidences:     []message.Msg{precommitsFromPiInVR[0]},
				Message:       message.NewLightProposal(proposal),
				OffenderIndex: signerIndex,
			})
			e.logger.Info("Misbehaviour detected", "rule", "PO", "incriminated", signer)
			continue oldProposalLoop
		}

		// Is there a precommit for anything other than nil from the proposer between the valid round and the round of
		// the proposal? If there is then that implies the proposer saw 2f+1 prevotes in that round and hence it should
		// have set that round as the valid round.
		precommitsFromPiAfterVR := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
			return m.R() > validRound && m.R() < proposal.R() && m.Value() != cmn.NilValue && m.Signers().Contains(signerIndex)
		})

		if len(precommitsFromPiAfterVR) > 0 {
			proofs = append(proofs, &rules.Proof{
				Type:          rules.Misbehaviour,
				Rule:          rules.PO,
				Evidences:     []message.Msg{precommitsFromPiAfterVR[0]},
				Message:       message.NewLightProposal(proposal),
				OffenderIndex: signerIndex,
			})
			e.logger.Info("Misbehaviour detected", "rule", "PO", "incriminated", signer)
			continue oldProposalLoop
		}

		// Do we see a quorum for a value other than the proposed value? If so, we have proof of misbehaviour.
		alternativeQuorum := e.msgStore.SearchQuorum(height, validRound, proposal.Value(), quorum)
		// Here the assumption is that in a single round it is not possible to have 2 value which quorum votes,
		// this would imply at least quorum nodes are malicious which is much higher than our assumption.
		if len(alternativeQuorum) > 0 {
			proofs = append(proofs, &rules.Proof{
				Type:          rules.Misbehaviour,
				Rule:          rules.PO,
				Evidences:     []message.Msg{aggregateSamePrevotes(alternativeQuorum)},
				Message:       message.NewLightProposal(proposal),
				OffenderIndex: signerIndex,
			})
			e.logger.Info("Misbehaviour detected", "rule", "PO", "incriminated", signer)
			continue oldProposalLoop
		}

		// Do we see a quorum of prevotes in the valid round? if not we can raise an accusation, since we cannot be sure
		// that these prevotes exist
		if e.msgStore.PrevotesPowerFor(height, validRound, proposal.Value()).Cmp(quorum) < 0 {
			/* We do not have a quorum of prevotes for valid round here.
			* However if the propose was for a value that got committed, we do not send the accusation.
			* NOTE: this is an effective way to reduce the number of accusations and prevent accusation spamming,
			* however we assume the risk of ignoring a potentially malicious committee member.
			* Indeed the fact that the same value got committed does not rule out the fact that the suspected
			* node was misbehaving. We can just infer that if he was misbehaving, he did so in line with the decision of the network.
			* The only way to rule out misbehaviour would be to check also that the value was committed at the propose round.
			* However the commit round is not deterministic between all nodes.
			 */
			if !e.isCommitted(proposal.Value(), proposal.H()) {
				// proposal was not committed --> send accusation
				proofs = append(proofs, &rules.Proof{
					Type:          rules.Accusation,
					Rule:          rules.PO,
					Message:       message.NewLightProposal(proposal),
					OffenderIndex: signerIndex,
				})
				e.logger.Info("Suspicious behavior detected", "rule", "PO", "suspect", signer)
			}
		}
	}
	return proofs
}

func (e *ruleEngine) prevotesAccountabilityCheck(height uint64, quorum *big.Int, committee *types.Committee) (proofs []*rules.Proof) {
	// ------------New and Old prevotes------------

	maxRoundForHeight := e.msgStore.GetMaxRoundSeen(height)
	if maxRoundForHeight == -1 {
		return nil
	}

	for r := int64(0); r <= maxRoundForHeight; r++ { // iterate over all prevotes in each round for this height
		prevotesR := e.msgStore.GetPrevotesByRound(height, r, nil)
		if len(prevotesR) == 0 {
			continue
		}

	SignersLoop:
		// for each signer look at their action
		for signerIndex := 0; signerIndex < committee.Len(); signerIndex++ {
			votesFromSigner := make(map[common.Hash]*message.Prevote)
			// this should be quick
			for _, prevote := range prevotesR {
				if prevote.Signers().Contains(signerIndex) {
					// there should be only one prevote per value
					if _, ok := votesFromSigner[prevote.Value()]; !ok {
						votesFromSigner[prevote.Value()] = prevote
					}
				}
			}

			if len(votesFromSigner) > 1 { // skip equivocations
				continue SignersLoop
			}

			for value, prevoteForValue := range votesFromSigner {
				if value == cmn.NilValue {
					continue SignersLoop
				}
				signer := committee.Members[signerIndex].Address
				correspondingProposals := e.msgStore.GetProposalsByRound(height, prevoteForValue.R(), func(m *message.Propose) bool {
					return m.Value() == prevoteForValue.Value()
				})

				// if there are no proposals for this value, a possible violation
				if len(correspondingProposals) == 0 {
					// if there are over quorum prevotes for this corresponding proposal's value, then it indicates current
					// peer just did not receive it. So we can skip the rising of such accusation.
					if e.msgStore.PrevotesPowerFor(height, prevoteForValue.R(), prevoteForValue.Value()).Cmp(quorum) < 0 {
						/* The rule for this accusation could be PVO as well since we don't have the corresponding proposal.
						* If the prevote was for a value that got committed, we do not send the accusation.
						* NOTE: this is an effective way to reduce the number of accusations and prevent accusation spamming,
						* however we assume the risk of ignoring a potentially malicious committee member.
						* Indeed the fact that the same value got committed does not rule out the fact that the suspected
						* node was misbehaving. We can just infer that if he was misbehaving, he did so in line with the decision of the network.
						* The only way to rule out misbehaviour would be to check also that the value was committed at the prevote round.
						* However the commit round is not deterministic between all nodes.
						 */
						if !e.isCommitted(prevoteForValue.Value(), prevoteForValue.H()) {
							proofs = append(proofs, &rules.Proof{
								Type:          rules.Accusation,
								Rule:          rules.PVN,
								Message:       prevoteForValue,
								OffenderIndex: signerIndex,
							})
							e.logger.Info("Suspicious behavior detected", "rule", "PVN", "suspect", signer)
						}
					}
					continue SignersLoop // we have no corresponding proposal, so we cannot check new and old prevote rules
				}

				// if there was a proposal found, check if prevote is valid
				// We need to ensure that we keep all proposals in the message store, so that we have the maximum chance of
				// finding justification for prevotes. This is to account for equivocation where the proposer send 2 proposals
				// with the same value but different valid rounds to different nodes. We can't penalise the signer of prevote
				// since we can't tell which proposal they received. We just want to find a set of message which fit the rule.
				// Therefore, we need to check all the proposals to find a single one which shows the current prevote is
				// valid.
				var prevotesProofs []*rules.Proof
				for _, proposal := range correspondingProposals {
					var proof *rules.Proof
					if proposal.ValidRound() == -1 {
						proof = e.newPrevotesAccountabilityCheck(height, prevoteForValue, proposal, signer, signerIndex)
					} else {
						proof = e.oldPrevotesAccountabilityCheck(height, quorum, proposal, prevoteForValue, signer, signerIndex)
					}
					if proof == nil {
						// If there is a corresponding proposal for which no proof was returned then we know the current prevote
						// is valid.
						continue SignersLoop
					}
					prevotesProofs = append(prevotesProofs, proof)
				}

				// There are no corresponding proposal for which the current prevote is valid. We prioritise misbehaviours over
				// accusation since they can be easily proved.
				for _, proof := range prevotesProofs {
					if proof.Type == rules.Misbehaviour {
						proofs = append(proofs, proof)
						continue SignersLoop
					}
				}

				// There were no misbehaviours for the current prevote, therefore, pick the first accusation
				if len(prevotesProofs) > 0 {
					proofs = append(proofs, prevotesProofs[0])
				}
			}
		}
	}
	return proofs
}

func (e *ruleEngine) newPrevotesAccountabilityCheck(height uint64, prevote message.Msg,
	correspondingProposal *message.Propose, signer common.Address, signerIndex int) (proof *rules.Proof) {
	// New Proposal, apply PVN rules

	// PVN: (Mr′<r,PC|pi)∧(Mr′<r′′<r,PC|pi)* ∧ (Mr,P|proposer(r)) <--- (Mr,PV|pi)

	// PVN2: [nil ∨ ⊥] ∧ [nil ∨ ⊥] ∧ [V:Valid(V)] <--- [V]: r′= 0,∀r′′< r:Mr′′,PC|pi=nil

	// PVN2, If there is a valid proposal V at round r, and pi never ever precommit(locked a value) before, then pi
	// should prevote for V or a nil in case of timeout at this round.

	// PVN3: [V] ∧ [nil ∨ ⊥] ∧ [V:Valid(V)] <--- [V]:∀r′< r′′<r,Mr′′,PC|pi=nil

	// There is no scope to raise an accusation for these rules since the only message in PVN that is not sent by pi is
	// the proposal, and you require the proposal before you can even attempt to apply the rule.

	// Since we cannot raise an accusation we can only create a proof of misbehaviour. To create a proof of misbehaviour
	// we need to have all the messages in the message pattern, otherwise, we cannot make any statement about the
	// message. We may not have enough information, and we don't want to accuse someone unnecessarily. To show a proof of
	// misbehaviour for PVN2 and PVN3 we need to collect all the precommits from pi and set the latest precommit round
	// as r' and we need to have all the precommit messages from r' to r for pi to be able to check for misbehaviour. If
	// the latest precommit is not for V, and we have all the precommits from r' to r which are nil, then we have proof
	// of misbehaviour.
	precommitsFromPi := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
		return m.R() < prevote.R() && m.Signers().Contains(signerIndex)
	})

	// Check for missing messages. If there are gaps those missing message could be the one that proves pi acted
	// correctly however since we don't have information and enough time has passed we are just going to ignore and move
	// to the next prevote.
	if len(precommitsFromPi) > 0 {
		sort.SliceStable(precommitsFromPi, func(i, j int) bool {
			return precommitsFromPi[i].R() < precommitsFromPi[j].R()
		})
		r := prevote.R()
		rPrime := precommitsFromPi[len(precommitsFromPi)-1].R()
		// Check if the difference between the previous round and current round is more than 1 then exit and return nil
		for i := len(precommitsFromPi) - 1; i >= 0 && (r-rPrime) <= 1; i-- {
			if precommitsFromPi[i].Value() != cmn.NilValue {
				// we found the latest non-nil precommit and we don't have gaps in the following ones
				pc := precommitsFromPi[i]

				// check for equivocation. If present, bail out on the checking of this rule. Remote peer has already been punished for equivocation
				precommitsAtRPrime := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
					return m.R() == pc.R() && m.Signers().Contains(signerIndex) && m.Value() != pc.Value()
				})
				if len(precommitsAtRPrime) > 0 {
					break
				}

				// if precommit at r' is for V, then all good --> no misbehaviour
				if pc.Value() == prevote.Value() {
					break
				}

				// precommit at r' is not for V --> remote peer is malicious
				e.logger.Info("Misbehaviour detected", "rule", "PVN", "incriminated", signer)
				proof := &rules.Proof{
					Type:          rules.Misbehaviour,
					Rule:          rules.PVN,
					Message:       prevote,
					OffenderIndex: signerIndex,
				}
				// to guarantee this prevote is for a new proposal that is the PVN rule account for, otherwise in
				// prevote for an old proposal, it is valid for one to prevote it if lockedRound <= vr, thus the
				// round jump is valid. This prevents from rising a PVN misbehavior proof from a malicious fault
				// detector by using prevote for an old proposal to challenge an honest slow validator.
				proof.Evidences = append(proof.Evidences, message.NewLightProposal(correspondingProposal))
				precommits := precommitsFromPi[i:]

				// we won't do aggregation for a single precommit.
				if len(precommits) == 1 {
					proof.Evidences = append(proof.Evidences, message.Msg(precommits[0]))
					return proof
				}

				// we have multiple precommits, do the distinct msg aggregation
				proof.DistinctPrecommits = rules.AggregateDistinctPrecommits(precommits)
				return proof
			}
			if i > 0 {
				r = rPrime
				rPrime = precommitsFromPi[i-1].R()
			}
		}
	}
	/* we end up here if:
	* - pi never locked (i.e. precommitted) before sending this prevote
	* - pi always precommitted nil
	* - we have gaps in the precommits
	* - latest non-nil precommit (at r') is for V
	* - latest non-nil precommit is equivocated
	 */
	return nil
}

func (e *ruleEngine) oldPrevotesAccountabilityCheck(height uint64, quorum *big.Int,
	correspondingProposal *message.Propose, prevote message.Msg, signer common.Address, signerIndex int) (proof *rules.Proof) {
	currentR := correspondingProposal.R()
	validRound := correspondingProposal.ValidRound()

	// If there is a prevote for an old proposal then pi can only vote for v or send nil (see line 28 and 29 of
	// tendermint pseudocode), therefore if in the valid round there is a quorum for a value other than v, we know pi
	// prevoted incorrectly. If the proposal was a bad proposal, then pi should not have voted for it, thus we do not
	// need to make sure whether the proposal is correct or not (which we would in the proposal checking rules, however,
	// a bad proposal will still exist in our message store, and it shouldn't have an impact on the checking of prevotes).

	alternativeQuorum := e.msgStore.SearchQuorum(height, validRound, correspondingProposal.Value(), quorum)
	if len(alternativeQuorum) > 0 {
		e.logger.Info("Misbehaviour detected", "rule", "PVO", "incriminated", signer)
		return &rules.Proof{
			Type:    rules.Misbehaviour,
			Rule:    rules.PVO,
			Message: prevote,
			Evidences: []message.Msg{
				message.NewLightProposal(correspondingProposal),
				// fast aggregate quorum prevotes into single one.
				aggregateSamePrevotes(alternativeQuorum),
			},
			OffenderIndex: signerIndex,
		}
	}

	overQuorumPrevotesForVFromValidRound := e.msgStore.PrevotesPowerFor(height, validRound, correspondingProposal.Value()).Cmp(quorum) >= 0

	if overQuorumPrevotesForVFromValidRound {
		// PVO: (Mr′′′<r,PV) ∧ (Mr′′′≤r′<r,PC|pi) ∧ (Mr′<r′′<r,PC|pi)∗ ∧ (Mr, P|proposer(r)) ⇐= (Mr,PV|pi)
		// PVO1: [#(V)≥2f+ 1] ∧ [V] ∧ [V ∨ nil ∨ ⊥] ∧ [ V: validRound(V) = r′′′] ⇐= [V]

		// if V is the proposed value at round r and pi did already precommit on V at round r′< r (it locked on it)
		// and did not precommit for other values in any round between r′and r then in round r either pi prevotes
		// for V or nil (in case of a timeout), Moreover, we expect to find 2f+ 1 prevotes for V issued at round
		// r′′′=validRound(V). Notice that, we can have other rounds in which there are 2f+ 1 prevotes for V, but it
		// must be the case at least for this round (as required by line 28).  Indeed, if pi precommitted for V a
		// round r′ != r′′′ then also at round r′we must have 2f+ 1 prevotes for V(will be checked by the precommit
		// rule C1). It follows that there is not relationship between the round r′′′ and r′,which must be set to
		// the last round (if multiple ones) in which pi precommitted for V.

		// Please note pi doesn't need to have precommite for V in valid round, since it could have timed out.
		// Rather we need to find the latest round for which pi committed for V and ensure any rounds after that pi
		// only precommitted for nil

		// PVO’:(Mr′<r, PV) ∧ (Mr′<r′′<r, PC|pi)∗ ∧ (Mr,P|proposer(r)) ⇐= (Mr,P V|pi)
		// PVO2: [#(V)≥2f+ 1] ∧ [V ∨ nil ∨⊥] ∧ [V:validRound(V) =r′] ⇐= [V];
		// if V is the proposed value at round r with validRound(V) =r′ then there must be 2f+ 1 prevotes
		// for V issued at round r′. If moreover, pi did not precommit for other values in any round between
		// r′and r(thus it can be either locked on some values or not) then in round r pi prevotes for V.

		// PVO1 and PVO2 can be merged together. We just need to fetch all precommits between (validRound, currentR)
		// check that we have no gaps and raise a misbehaviour if the last one is not for V.

		precommitsFromPi := e.msgStore.GetPrecommits(height, func(m *message.Precommit) bool {
			return m.R() > validRound && m.R() < currentR && m.Signers().Contains(signerIndex)
		})

		if len(precommitsFromPi) > 0 {
			// sort by round ascending
			sort.SliceStable(precommitsFromPi, func(i, j int) bool {
				return precommitsFromPi[i].R() < precommitsFromPi[j].R()
			})

			// ensure there are no gaps
			if precommitsFromPi[0].R() != validRound+1 || precommitsFromPi[len(precommitsFromPi)-1].R() != currentR-1 {
				return nil
			}
			for i := 1; i < len(precommitsFromPi); i++ {
				prev, cur := precommitsFromPi[i-1].R(), precommitsFromPi[i].R()
				diff := math.Abs(float64(cur) - float64(prev))
				if diff > 1 {
					// at least one round's precommit is missing
					return nil
				}
			}

			// If the last precommit for notV is after the last one for V, raise misbehaviour
			// If all precommits are nil, do not raise misbehaviour. It is a valid correct scenario.
			lastRoundForV := int64(-1)
			lastRoundForNotV := int64(-1)
			for _, pc := range precommitsFromPi {
				if pc.Value() == prevote.Value() && pc.R() > lastRoundForV {
					lastRoundForV = pc.R()
				}

				if pc.Value() != prevote.Value() && pc.Value() != cmn.NilValue && pc.R() > lastRoundForNotV {
					lastRoundForNotV = pc.R()
				}
			}

			if lastRoundForNotV > lastRoundForV {
				e.logger.Info("Misbehaviour detected", "rule", "PVO12", "incriminated", signer)
				proof := &rules.Proof{
					Type:          rules.Misbehaviour,
					Rule:          rules.PVO12,
					Message:       prevote,
					OffenderIndex: signerIndex,
				}
				proof.Evidences = append(proof.Evidences, message.NewLightProposal(correspondingProposal))
				// we won't do aggregation for a single precommit.
				if len(precommitsFromPi) == 1 {
					proof.Evidences = append(proof.Evidences, message.Msg(precommitsFromPi[0]))
					return proof
				}
				// aggregate distinct precommits
				proof.DistinctPrecommits = rules.AggregateDistinctPrecommits(precommitsFromPi)
				return proof
			}
		}
	}

	// if there is no misbehaviour of the prevote msg addressed, then we lastly check accusation.
	if !overQuorumPrevotesForVFromValidRound {
		/* We do not have a quorum of prevotes for valid round here.
		* However if the prevote was for a value that got committed, we do not send the accusation.
		* NOTE: this is an effective way to reduce the number of accusations and prevent accusation spamming,
		* however we assume the risk of ignoring a potentially malicious committee member.
		* Indeed the fact that the same value got committed does not rule out the fact that the suspected
		* node was misbehaving. We can just infer that if he was misbehaving, he did so in line with the decision of the network.
		* The only way to rule out misbehaviour would be to check also that the value was committed at the prevote round.
		* However the commit round is not deterministic between all nodes.
		 */
		if !e.isCommitted(prevote.Value(), prevote.H()) {
			e.logger.Info("Suspicious behavior detected", "rule", "PVO", "suspect", signer)
			return &rules.Proof{
				Type:          rules.Accusation,
				Rule:          rules.PVO,
				Message:       prevote,
				Evidences:     []message.Msg{message.NewLightProposal(correspondingProposal)},
				OffenderIndex: signerIndex,
			}
		}
	}

	return nil
}

func (e *ruleEngine) precommitsAccountabilityCheck(height uint64, quorum *big.Int, committee *types.Committee) (proofs []*rules.Proof) {
	// ------------precommits------------
	// C: [Mr,P|proposer(r)] ∧ [Mr,PV] <--- [Mr,PC|pi]
	// C1: [V:Valid(V)] ∧ [#(V) ≥ 2f+ 1] <--- [V]

	maxRoundForHeight := e.msgStore.GetMaxRoundSeen(height)
	if maxRoundForHeight == -1 {
		return nil // No messages for this height, nothing to check.
	}

	for r := int64(0); r <= maxRoundForHeight; r++ {
		precommitsInR := e.msgStore.GetPrecommitsByRound(height, r, nil)
		if len(precommitsInR) == 0 {
			continue
		}
	signerLoop:
		for signerIndex := 0; signerIndex < committee.Len(); signerIndex++ {
			votesForSigner := make(map[common.Hash]*message.Precommit)
			for _, precommit := range precommitsInR {
				if precommit.Signers().Contains(signerIndex) { // current signer voted for this precommit value
					// pull out the vote per value
					if _, ok := votesForSigner[precommit.Value()]; !ok {
						votesForSigner[precommit.Value()] = precommit
					}
				}
			}
			if len(votesForSigner) > 1 { // equivocation skip here, checked separately
				continue signerLoop
			}

			for value, precommit := range votesForSigner {
				if value == cmn.NilValue {
					continue signerLoop // there is only one entry in votesForSigner which is nil so continue to signerloop
				}
				// Do we see a quorum for a value other than the proposed value? If so, we have proof of misbehaviour.
				excludeValue := value
				alternativeQuorum := e.msgStore.SearchQuorum(height, r, excludeValue, quorum)
				// Here the assumption is that in a single round it is not possible to have 2 value which quorum votes,
				// this would imply at least quorum nodes are malicious which is much higher than our assumption.
				signer := committee.Members[signerIndex].Address
				if len(alternativeQuorum) > 0 {
					proofs = append(proofs, &rules.Proof{
						Type:          rules.Misbehaviour,
						Rule:          rules.C,
						Evidences:     []message.Msg{aggregateSamePrevotes(alternativeQuorum)},
						Message:       precommit,
						OffenderIndex: signerIndex,
					})
					e.logger.Info("Misbehaviour detected", "rule", "C", "incriminated", signer)
					continue signerLoop
				}

				// Do we see a quorum of prevotes in the same round? if not we can raise an accusation, since we cannot be sure
				// that these prevotes do exist, this block also covers the Accusation of C since if over quorum prevotes for
				// V indicates that the corresponding proposal of V do exist, thus we don't need to raise accusation for the missing
				// proposal since over 2/3 member should all ready received it
				if e.msgStore.PrevotesPowerFor(height, r, value).Cmp(quorum) < 0 {
					/* We do not have a quorum of prevotes for this precommit to be justified.
					* However if the precommit was for a value that got committed, we do not send the accusation.
					* NOTE: this is an effective way to reduce the number of accusations and prevent accusation spamming,
					* however we assume the risk of ignoring a potentially malicious committee member.
					* Indeed the fact that the same value got committed does not rule out the fact that the suspected
					* node was misbehaving. We can just infer that if he was misbehaving, he did so in line with the decision of the network.
					* The only way to rule out misbehaviour would be to check also that the value was committed at the precommit round.
					* However the commit round is not deterministic between all nodes.
					 */
					if !e.isCommitted(value, height) {
						proofs = append(proofs, &rules.Proof{
							Type:          rules.Accusation,
							Rule:          rules.C1,
							Message:       precommit,
							OffenderIndex: signerIndex,
						})
						e.logger.Info("Suspicious behavior detected", "rule", "C1", "suspect", signer)
					}
				}
			}
		}
	}
	return proofs
}

// aggregateSamePrevotes assumes the votes are for the same msg. It is a convenience wrapper whose main function is to convert from
// []*message.Prevote to []message.Vote.
func aggregateSamePrevotes(prevotes []*message.Prevote) *message.Prevote {
	// shortcircuit if we have a single prevote, no need to get into aggregation
	if len(prevotes) == 1 {
		return prevotes[0]
	}
	votes := make([]message.Vote, len(prevotes))
	for i, prevote := range prevotes {
		votes[i] = prevote
	}
	return message.AggregatePrevotesSingle(votes)
}
