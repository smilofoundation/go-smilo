# ZBFT: Byzantine fault tolerant consensus with open staking in the node

**TLDR:** ZBFT is the consensus engine of go-smilo for chains where anyone who bonds coin can take part. It is the Tendermint algorithm (the voting rules, the locks and the two thirds quorum are unchanged) with the parts which made Tendermint chains closed taken out of contracts and put into the node: staking, the committee and the epochs. This document says what ZBFT is, how each part works, what is built and tested, and what is not. It does not claim anything it did not verify; where a claim is only a model or a review, it says so. Status of 2026-12-17: the engine runs on real processes with native staking, term keys, a drawn committee, a beacon for the seed, a lottery of proposers, evidence and penalties and a social recovery; the anonymous stage (seats as private notes, stage B) is built and runs on real processes with real proofs (release v1.17.11.19), with test keys of one party, no real ceremony and no review by a cryptographer. The reference with the keys and calls is `docs/zbft.md`.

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
staker --unbond (seats)---------> unbonding queue (released after the unbonding period, and after the evidence window of its term keys)
staker --claim------------------> the coin of the queue entries which are due
```

- A **seat** is a fixed amount of coin (the `seat-size` of the genesis). A staker has a whole number of seats. One seat is one vote.
- The records are in the storage of one reserved account (`0x...5a42`). The account has no code and a nonce of 1 (an account with no code and a nonce of 0 is deleted by the clearing of empty accounts, and its storage with it). The transactions are ordinary transactions sent to the account: the node handles a call to it (`core/vm/zbft_staking.go`); a call by CALLCODE, DELEGATECALL or STATICCALL does nothing, and staking is refused in a private transaction.
- The first bond of a staker registers its **consensus key** (a BLS key) with a **proof of possession** (a signature by the key over a message with the tag `ZBFT-POP-v1`, the chain id, the staker and the key: it cannot be copied by another staker or on another chain). The chain keeps no enode of a staker (the consensus messages go over the engine channel of the p2p server, to the peers found by their address). A key is registered once, for ever.
- An **unbond** takes seats out of the committee of the next epoch; the coin waits in a queue for the unbonding period. It is refused if it would leave two or three stakers, or none: a BFT network needs one or at least four. A staker which has term keys is not released before the evidence against them can not come any more (the end of the last term it has a key for, plus the evidence window), so a penalty can always be taken from its stake. The keys of a term are deleted from the state when its window closes; the seal address and the BLS key stay marked used.
- The account holds at least what it owes (bonded seats and the queues). More is possible (anyone can send it coin, or destroy a contract into it): that surplus is a donation and belongs to nobody; the code never reads a balance to decide an amount.
- The parameters (`seat-size`, `unbonding-period`, `max-committee-size`) are in the genesis and change only by a hard fork. There is no operator.

## 4. Epochs and the committee (built, with the stakers as the committee)

An epoch is a number of blocks (`epoch-period`). The last block of an epoch carries the committee of the next one in its header. The committee is computed from the staking state after the transactions of that block, in code every node runs (the miner, the validator of a proposal and the node which imports the block): a header whose epoch differs from the computed one is refused. The committee is the stakers with seats, by seats, then by the order of their first bond, then by address, at most `max-committee-size`. It cannot fail: if the staking gives no committee a BFT network can run, the committee of the epoch before stays.

## 5. Term keys, the draw, the lottery, penalties, the beacon (built)

Each of these is in the code of this branch; `docs/zbft.md` is the reference with the keys, transactions and calls.

- **Term keys.** A term (`term-length` blocks) is the life of a key. A staker registers a fresh key (seal key and BLS key, with proofs) for each seat for each term, at least `term-freeze` blocks before it; a key is registered once, ever. Votes and proposals name the term key, never the long term address of the staker; the fees go to the staker (`--zbft.payout`). The aim: a vote on chain does not show who the staker is, and an attack on the staker's address does not reach the key of an earlier term. One node runs one key.
- **A random committee.** Each epoch the committee is drawn from the keys of the term by the seed of the epoch: the keys with the smallest `keccak(tag, seed, key)`. Integer arithmetic only, the same on every platform. A key which joins or leaves changes at most one place. Small stakers get turns, and the committee of an epoch is not known more than two epochs ahead.
- **The seed (a beacon).** The seed of an epoch is made two epochs before from the BLS signatures of the members of the committee over a message which names the chain, the epoch and the seed before. A member can reveal its signature in its own window of the epoch or not; it cannot choose it. A missing reveal costs a small penalty and three in a row put the staker out of the draw for a term. The bias that is left is one bit for each member which reveals after others (every member sees the earlier ones; a coalition of k members chooses among 2^k seeds), at the price of the fines. It is a bias and it is priced; it is not a proof of randomness. A reviewer should read `consensus/zbft/staking/beacon.go` (short) and the research note in the issue.
- **A secret proposer (lottery).** Each member checks privately, with a verifiable random function, whether it may propose in a round and shows the proof with its block; the designated proposer of the round is always allowed, so a round always has a proposal. Agreement does not depend on who proposes (votes are counted by block hash); the lock code takes the value of a vote from the proposal it is for.
- **Penalties.** Keys which sign two conflicting votes or proposals can be proved guilty by anyone with a transaction, with the two signatures: the staker loses a tenth of its stake, and one percent more for each other key of the same term which is proved guilty, whichever is reported first (a cartel pays more for each key than a single key which slips, and the order of the reports does not lower the price; at most the whole stake) (whole seats are burned, the rest is taken from claims), is out of the committee for a number of terms, and the reporter gets a tenth of the burn. A key which does not reveal loses 0.1% of the stake per miss. Penalties are burned, never minted into someone's account. Every node watches the messages and sends the evidence it finds, from its own account, so a coalition which would keep it off the chain has to censor every honest node.
- **The rules of the paper (`slash-rule-bps`).** The accountability rules of Tendermint (PN, PO, PVN, PVO, PVO12, C and C1; the paper "The latest gossip on BFT consensus", as in Autonity) are enforced on the chain. Each node keeps the messages of the last 128 heights and runs a rule engine over the old ones. A misbehaviour (messages of the key alone prove it) is reported with its proof and punished like an equivocation; a suspicion (the key may have missed a message) is reported as an accusation, and the key has `innocence-window` blocks to put the messages which clear it on the chain, or it is punished. The chain keeps the hash of the committee of each epoch and verifies the signatures itself, so a report needs no trust in the reporter. The proposer rules are not enforced (the lottery lets several keys propose), so a key which answers an accusation of a prevote with a proposal it signed itself clears it, there is one severity and one penalty (`slash-rule-bps`), and a staker can make an honest key send one innocence transaction per window; see `docs/zbft.md`.
- **A recovery rule.** Epochs are counted in blocks, so a committee which is gone does not rotate: the chain halts, and it must. No rule which lets fewer than two thirds of the committee decide is safe, so there is none. What exists is a social recovery: the operators agree on a block and put in the config of the nodes a fork with the members which are alive and the stakers to eject; from that block to the end of the epoch the committee is the one of the fork. It is a hard fork, chosen by people, and the chain says so.
- **Votes without an address list on chain.** Votes spread peer to peer over the `zbft` capability to a few random peers, and a node which is not in the committee relays them; the chain holds no list of addresses of the members. This only makes it harder to see where a vote came from; it is not privacy.
- **Stage B (anonymous holders):** a seat as a private note and a zero knowledge proof which registers a key and applies the verdicts. A new construction, not reviewed by a cryptographer, **built** (release v1.17.11.19: five Groth16 circuits, the operations in the reserved account, the validity rule, live tests with real proofs; the keys in the tests are of one party and no ceremony has been run for a real chain); the written construction, what was measured and what is built, part by part, are in [ZBFT stage B](zbft-stage-b.md).

## 5b. Limits of the staking (known)

- Staking is public only: a private transaction or private contract which calls the staking account is refused.
- A staker which is the only one cannot unbond, and four stakers cannot become three: the committee must stay one or at least four. For the same reason, a committee exclusion (a guilty key, a jail) is skipped when it would leave two, three or none: a chain of four stakers cannot punish by exclusion.
- The proof of possession and the proofs of the term keys are checked with a flat gas; the time of the pairings was not measured on slow machines.
- The parameters are in the genesis; the node refuses a new genesis file which changes any of them on a chain with blocks (only a recovery fork above the head is taken; one the head has reached is refused with the block to rewind to).
- One node runs one key; a staker with k seats runs k nodes (a design choice: a node with many keys would link them).

## 6. Fees and rewards

Rewards are the fees: the tip of a transaction goes to the proposer of the block (the account of the key which sealed it); nothing is minted. A ZBFT chain therefore needs `isGasRefunded` false (with it the tip goes back to the sender and nothing is left to pay). A quiet chain pays little: a price of zero or a private transaction pays nothing.

With `reward-share-bps` in the genesis, a part of each fee is set aside instead, in the staking account, in the pool of the term of the block. The split is made where the fee is credited, so the proposer can not spend it first, and the coin only moves. At the end of the evidence window of the term the pool is shared equally between the keys which were active, and the staker of a key which was silent owes `silent-bps` of a seat, burned (a key which was proved guilty gets neither: it has its own penalty). A key is active or silent by the activity proofs in the headers: the block n carries the aggregate of the precommits for the block n-5, so every node counts the same absences, and a key which is absent in more than half of the blocks it was seated for (at least `min-sample` of them) is silent. The proposer chooses which precommits it puts in the proof, so it can make a key look absent in its own blocks; the majority threshold and the minimum sample are the answer, and a few such blocks never make a key silent. An unbond of a staker with keys is not paid before the keys of its last term are settled, so a staker can not leave before the penalty reaches its stake. The reporter of an equivocation is paid from the fees too: its share of the penalty (10% by default) is taken at once from the fee pool of the term of the guilty key, as much as the pool holds, and the whole penalty is burned. A chain which sets no fees aside keeps the old rule (10% of what is burned), because a chain with no fees would pay a reporter nothing. A penalty of less than one seat is burned only when the staker claims or leaves, so the reporter can be paid before it is burned; that is bounded by the share of one seat for each staker, which still owes the whole debt.

### 6b. The oracle (built, optional)

A chain with an `oracle` in its genesis has a price oracle in the node: the oracle contract of Autonity (commit and reveal, a median, a fine for the outliers, a reward by performance) as native code in the staking account. The voter is the staker, by its address, because the keys of a term are anonymous; its weight is its seats (the least of those at the commit and at the close of the round), so splitting a stake gains nothing. Each round the block takes the median by seats of the revealed prices, drops the outliers, fines them with the contract's own formula (in basis points of the stake, capped, in big integers because the formula overflows 256 bits for a tiny median), and writes the price in the state, where a contract reads it with a static call and an RPC reads it. A price needs a minimum of voters and a quorum of the bonded seats; without them the last price stays and nobody is fined. A part of the pool of the fees of a term (`share-bps`) pays the voters by `confidence x seats` of their good reports, at the settlement of the term. Limits: a voter with the quorum share sets the price, a lazy voter who repeats the last price is not seen, and a round holds a fixed number of voters, first come.

## 7. What was tested

- The engine on real processes (`consensus/e2e`): four validators with native staking make blocks, process public and private transactions, keep the same chain and end an epoch with the committee in the header; with one validator down the chain goes on, with two down it stops and makes no block without a quorum.
- The staking on real processes: bond, a bond of half a seat refused, unbond refused when it would leave three, a claim before the unbonding period refused; term keys registered and refused (another staker's proof, a key twice) and the network signed by the new keys after the term boundary; the lottery (144 proposals for 60 blocks, every member proposed, the same chain on every node); evidence of an equivocation (bad evidence refused, good evidence: debt, jail, guilty key, reporter reward, a second report refused, the chain goes on); the beacon (every member revealed in its window in three epochs, five different seeds, the same on every node, no debt); the recovery (two of four members stopped, the chain halts, a fork restarts it with the member that is alive, the dead stakers are jailed).
- Unit tests of each part, and mutation checks of the staking (penalties, evidence), the beacon (nine changes of the code, all caught), the lottery order and the detector.
- The Tendermint chains are unchanged: their tests, the golden tests of the headers and of the state roots pass unchanged (the new header field is optional and last).
- Reviews of the plan and the code by agents who did not write them are listed in the pull request with what they found.

## 8. What is not verified

- That Tendermint's accountability rules and its safety argument hold with a lottery of proposers and a drawn committee: argued and tested on real processes, not proved.
- The soundness of the anonymous stage (built, but not proved: reviews, tests and mutants only, and no cryptographer has looked at it).
- Behaviour with dropped messages, on a wide area network, with large blocks, a power loss, or a partial mesh. Everything ran on one host.
- The cost of the proofs in time on slow machines (the gas of a bond is a first guess).
- The bias of the seed: one bit for each member which reveals after others, priced by the fine (a model, not a measured result). Nobody who is not the author has reviewed the design of the beacon.
- The committee odds are a model with independent members.
- The rules of the paper: the verifiers are those of Autonity, ported and tested (also with a fuzzer for the decoding); the rule engine was tested on real processes with one byzantine node and with only honest ones, not under a partition, with dropped messages, or on a wide area network. A node which lost its messages cannot answer an accusation.

## 9. References

- Tendermint: Buchman, Kwon, Milosevic, "The latest gossip on BFT consensus" (arXiv 1807.04938).
- Autonity (the contracts which ZBFT replaces by node code).
- Issue 252 of go-smilo (the design and its reviews), `docs/zbft.md` (the draw and the safety note), `docs/runbooks/add-consensus-engine.md`.
