# ZBFT: Byzantine fault tolerant consensus with open staking in the node

**TLDR:** ZBFT is the consensus engine of go-smilo for chains where anyone who bonds coin can take part. It is the Tendermint algorithm (the voting rules, the locks and the two thirds quorum are unchanged) with the parts which made Tendermint chains closed taken out of contracts and put into the node: staking, the committee and the epochs. This document says what ZBFT is, how each part works, what is built and tested, and what is designed but not built. It does not claim anything it did not verify; where a claim is only a model or a review, it says so. Status of 2026-12-12: the engine runs with native staking on real processes; term keys, the secret proposer, the sampled committee, slashing and votes without an address list are designed, not built.

## 1. Why a new engine

Tendermint chains of Autonity (go-smilo's `tendermint` engine) have an open registration of validators but a closed core:

- One operator account of the Autonity contract can mint the stake token, upgrade the contract and change the size of the committee, the unbonding period and the slasher. Open staking means little while such a key exists.
- The committee is the top stakers by bonded stake: a plutocracy, and the same members every epoch.
- The members register their network address on chain, so every member can be found and attacked. The proposer of every round is known before the round.

ZBFT changes these three things and leaves the rest. Existing Tendermint chains are not touched: ZBFT is its own engine (`consensus/zbft`, genesis key `zbft`, mix digest `Smilo ZBFT`) and the Tendermint chains pass their tests unchanged.

## 2. What does not change from Tendermint

Votes are on blocks. In a round the proposer proposes a block, the committee prevotes, then precommits; a block with more than two thirds of the voting power in precommits is committed. A node locks on the value it precommits and only prevotes another value if it has seen a quorum of prevotes for it in a later round. Votes carry a BLS signature, and the votes of a round are combined into one signature with a bitmap of the signers. Finality is immediate: a committed block is final. Safety (no two blocks committed at one height) holds while less than a third of the voting power is Byzantine. Liveness holds after the network is synchronous again and while two thirds of the voting power is online.

ZBFT keeps the Go code of this algorithm as it is (a copy of `consensus/tendermint/core`), and its tests (the copy carries the tests of the original, adapted).

## 3. Native staking (built)

The stake is the native coin. Nothing is minted: the supply is fixed by the genesis and the fees; no token, no contract and no key can create coin.

```
staker --bond (value = k seats)--> staking account (a reserved address, storage in the state)
staker --unbond (seats)---------> unbonding queue (released after the unbonding period)
staker --claim------------------> the coin of the queue entries which are due
```

- A **seat** is a fixed amount of coin (the `seat-size` of the genesis). A staker has a whole number of seats. One seat is one vote.
- The records are in the storage of one reserved account (`0x...5a42`). The account has no code and a nonce of 1 (an account with no code and a nonce of 0 is deleted by the clearing of empty accounts, and its storage with it). The transactions are ordinary transactions sent to the account: the node handles a call to it (`core/vm/zbft_staking.go`); a call by CALLCODE, DELEGATECALL or STATICCALL does nothing, and staking is refused in a private transaction.
- The first bond of a staker registers its **consensus key** (a BLS key) with a **proof of possession** (a signature by the key over a message with the tag `ZBFT-POP-v1`, the chain id, the staker and the key: it cannot be copied by another staker or on another chain) and its **enode** (an IP address and the endpoint of the consensus network, no host name, so every node parses it the same). A key is registered once, for ever.
- An **unbond** takes seats out of the committee of the next epoch; the coin waits in a queue for the unbonding period. It is refused if it would leave two or three stakers, or none: a BFT network needs one or at least four.
- The account holds at least what it owes (bonded seats and the queues). More is possible (anyone can send it coin, or destroy a contract into it): that surplus is a donation and belongs to nobody; the code never reads a balance to decide an amount.
- The parameters (`seat-size`, `unbonding-period`, `max-committee-size`) are in the genesis and change only by a hard fork. There is no operator.

## 4. Epochs and the committee (built, with the stakers as the committee)

An epoch is a number of blocks (`epoch-period`). The last block of an epoch carries the committee of the next one in its header. The committee is computed from the staking state after the transactions of that block, in code every node runs (the miner, the validator of a proposal and the node which imports the block): a header whose epoch differs from the computed one is refused. The committee is the stakers with seats, by seats, then by the order of their first bond, then by address, at most `max-committee-size`. It cannot fail: if the staking gives no committee a BFT network can run, the committee of the epoch before stays.

## 5. What is designed and not built yet

Each of these is in the plan of issue 252; none is in the code of this branch. They are listed so a reader does not mistake the design for the implementation.

- **Term keys.** A term (about a day) is the life of a key. A staker registers a fresh key for each seat for each term, with a proof of possession; votes and proposals name the term key, never the long term address of the staker. A key is registered once. The aim: a vote on chain does not show who the staker is, a bribe or an attack on the staker's address does not reach the key of an earlier term.
- **A random committee.** Each epoch the committee is drawn at random from the keys of the term, so small stakers get turns and the committee of an epoch is not known long before. The draw is integer arithmetic only, from a seed (the package `consensus/zbft/draw` has the draw and its tests: it is the same on every platform). The odds of a committee in which an attacker has a third (which stops the chain): with 20 percent of the stake and 200 members, about once in 11 years; with 25 percent and 200 members, about 76 times a year (binomial model, 30 minute epochs). The issue's rule that a rotation needs 80 percent of the seats lets a coalition of 20 percent reach 25 percent of the committee, so the second number is the one that counts for that rule. Drawing without replacement is better. A committee of a third or more adversarial members stops the chain for sure and breaks safety only if the adversary also controls the network.
- **A recovery rule.** Epochs are counted in blocks, so a stalled committee never rotates. A rule (a wall clock epoch, or a redraw after some time without a block) is needed before the draw is used: this is an open design point.
- **A secret proposer.** Each committee member checks privately, with a verifiable random function, whether it may propose in a round, and shows the proof with its block. Several winners are possible. Agreement does not depend on who proposes (votes are counted by block hash); the lock code and the accountability rules which assume one proposer per round have to change, and the proof must be inside the signed proposal message.
- **Verdicts and slashing.** After an evidence window the chain judges keys, not people: honest and active keys are rewarded, silent keys lose a little, keys which signed two conflicting votes or proposals lose more, more if more keys of the term were guilty (against a cartel). Penalties are burned. The coin of a staker is locked until the verdicts of its keys are applied. Evidence has to be kept for the window.
- **Votes without an address list on chain.** Votes spread peer to peer; this only makes it harder to see where a vote came from, it is not privacy.
- **Stage B (anonymous holders):** a seat as a private note and a zero knowledge proof which registers a key and applies the verdicts. A new construction, not reviewed by a cryptographer, not part of this branch.

## 5b. Limits of this state of the staking (known, to be fixed before the PR is final)

- The staker and the node are one account: the address which bonds is the address of the node key, and the tip of a block goes to it. A separate payout address and a term key come with the term keys.
- The proof of possession is checked at the first bond with a flat gas of 250,000 for the whole bond; the cost of the two pairings was not measured.
- Staking is public only: a private transaction or private contract which calls the staking account is refused.
- A staker which is the only one cannot unbond, and four stakers cannot become three: the committee must stay one or at least four.
- The parameters of the staking are in the genesis; a change after the chain has blocks is not yet refused by the compatibility check of the node (to do).

## 6. Fees and rewards

Rewards are the fees: the tip of a transaction goes to the proposer of the block (the account of the key which sealed it); nothing is minted. A ZBFT chain therefore needs `isGasRefunded` false (with it the tip goes back to the sender and nothing is left to pay). A quiet chain pays little: a price of zero or a private transaction pays nothing.

## 7. What was tested

- The engine on real processes (`consensus/e2e`): four validators with native staking make blocks, process public and private transactions, keep the same chain, end an epoch at its boundary with the committee in the header; with one validator down the chain goes on, with two down it stops and makes no block without a quorum.
- The staking on real processes (`TestZBFTStaking`): a staker bonds two more seats, a bond of half a seat is refused and the coin stays with the sender, an unbond which would leave three stakers is refused, an unbond of one seat is accepted, a claim before the unbonding period is refused, the committee in the header of the epoch block has the new seats (two votes for the staker, one for the others), and the claim after the period pays the coin back.
- The staking through the EVM (`core/zbft_staking_test.go`): bond, refused calls, unbond and claim in blocks of a chain which executes them; after every block the balance of the staking account is at least what it owes.
- The staking state (`consensus/zbft/staking`, 95 percent coverage): bond and refusals (proof of another key, of another staker, of another chain, a zero proof, a host name in the enode), unbond and claim in order, the committee floor, the limit of the queue, the order of the committee, and a random sequence of operations which never breaks the coin: what is bonded and queued is what was put in less what was claimed.
- The copy of the Tendermint tests, adapted (equal seats, the committee of the staking, no contract tests).
- The draw: determinism, uniformity (a gross-bias check), no modulo bias, fixtures checked against an independent implementation in Python, exact odds.
- The Tendermint chains are unchanged: their end to end test and the packages touched by the changes of the node pass.
- Mutation tests of the rules, and reviews of the plan and the code by agents who did not write them: they are listed in the pull request with what they found.

## 8. What is not verified

- That Tendermint's accountability rules and its safety argument hold with a sampled committee and a secret proposer (not built).
- The soundness of the anonymous stage.
- Behaviour with dropped messages on real processes, on a wide area network, with large blocks, a power loss, or a partial mesh.
- The cost of the proof of possession in time (the gas of a bond is a first guess).
- The seed of the random draw has a one bit bias for each withheld block (a model of the plan review, not a proof); the rule for the seed is a proposal.

## 9. References

- Tendermint: Buchman, Kwon, Milosevic, "The latest gossip on BFT consensus" (arXiv 1807.04938).
- Autonity (the contracts which ZBFT replaces by node code).
- Issue 252 of go-smilo (the design and its reviews), `docs/zbft.md` (the draw and the safety note), `docs/runbooks/add-consensus-engine.md`.
