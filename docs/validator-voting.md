# Changing the validators by vote (QBFT, HotStuff, Jolteon, chained HotStuff, Fast-HotStuff and MonadBFT)

**TLDR:** from the block `validator-vote-block` on, the validators of a `qbft`, `hotstuff`, `jolteon`, `chainedhotstuff`, `fasthotstuff` or `monadbft` chain add and drop validators by votes in the block headers. More than half of the current validators are needed. Without that key the validators are the ones of the genesis, for ever. [Jolteon, chained HotStuff and Fast-HotStuff](#jolteon-and-chained-hotstuff) do it differently (checkpoints, one change an epoch, certificates which need two lists for a while): read that section for them, the rest of this page is for QBFT and HotStuff.

## Switch it on

In the engine section of the genesis config, on a new chain or on a running one (every node has to have it before the block):

```
"hotstuff": { "epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": 2000, "validator-vote-block": 1000000 }
```

- A running chain: stop each node, run `geth init` with the changed genesis file, start it. The block has to be above the head. Once the chain has passed it, neither the block nor `epoch` can change.
- A node of an older release refuses the first header with a vote and stops following the chain.

## Voting

On the console or over RPC of a validator (`qbft.` on a QBFT chain):

```
hotstuff.propose("0x<address>", true)    // add; false: drop
hotstuff.proposals                       // what this node votes for
hotstuff.discard("0x<address>")          // stop voting
hotstuff.getVotes("latest")              // the validators and the open votes
hotstuff.getValidators("latest")
```

- `propose` sets what this node votes for, in the blocks **it** proposes: one vote a block. It is kept in memory only; a restart forgets it.
- A validator has one open vote about an address; a later one replaces it. It has at most 64 open votes; the oldest goes for a new one. A vote passes with **more than half** of the current validators (3 of 4, 3 of 5, 4 of 6). It takes effect from the next block.
- A vote to add a validator or to drop a stranger counts for nothing. The last validator cannot be dropped.
- A validator which is dropped takes its open votes with it. Only the address of the current vote is looked at: a vote which became a majority because the set shrank passes with the next vote about it, which a supporter casts in the next block it proposes.
- The open votes are dropped at every block whose number divides by `epoch` (default 30000). That block carries no vote.
- **Whoever reaches the `hotstuff` or `qbft` RPC namespace of a validator steers its vote.** Do not expose it.

## Before you add a validator

- **Start the node first** (synced, `--mine`, connected). It counts in the quorum from the next block: with a chain of four which becomes five, four seals are needed, so one more node which is down stops the chain. **Adding validators which do not run can stop a small chain for good**, because no block can be made to vote them out.
- A node which is not a validator signs nothing, and can mine already: it starts to take part when the vote passes.

## What the headers say

- The header of block N names the validators of block N+1: the ones of block N-1's header, changed by the vote of N. The seals of N are checked against the validators of N's parent.
- The voter is the coinbase of the block.
- The open votes are not stored: a node reads them from the headers since the last epoch block, so a node which syncs gets the same result.

## A sealed block stays

From `validator-vote-block` on, a node never drops a block of its chain for a longer one (`Refused a chain which drops a sealed block` in the log). Without this, the keys of validators which were dropped could write another history from a block at which they were validators. Two consequences:

- A **new node**, or one which was off since before a validator was dropped, has no chain which it can trust: give it a recent block, `--eth.requiredblocks <number>=<hash>`, from a source you trust. It refuses a block of another hash at that number, and it only holds on to sealed blocks once its chain has passed it. Without this a peer with removed keys can give it another history, and it stays on that one.
- A node which **already is on the wrong history** recovers the same way: restarted with the required block, it goes back to before the number where its chain has another block (`The chain has another block than the required one, rewinding`) and syncs from there. The blocks above are removed, so check the hash: with a wrong one the node goes back and then finds no peer with that block.
- A longer chain which drops a sealed block is an import error (`the chain is longer and drops a sealed block of this node: not taken`), and the peer which gave it is disconnected.
- If more than a third of the validators were faulty and two blocks of one height were sealed, the nodes stay on the one they saw first. The operators have to choose, with `debug.setHead`.

## What it does not do

- A HotStuff chain with [BLS certificates](hotstuff.md#bls-certificates): a vote to add a validator carries its BLS key (`hotstuff.proposeWithKey`).
- No vote from a contract, no weights: one validator, one vote.
- No automatic removal of a validator which is down or misbehaves.
- The new validator's messages of its first height can reach a node before the block which adds it. A node keeps them if there is an open vote to add that address and the message is signed by it (at most 64 messages, 16 MiB). If they are lost, the view changes once.

## Jolteon and chained HotStuff

**Fast-HotStuff (`fasthotstuff`, from `v1.17.11.45`) has the same rules and the same RPC under its own name (`fasthotstuff.propose`, ...) and the same two genesis keys in its `fasthotstuff` section.** Read "Jolteon" below as "Fast-HotStuff" with the 2-chain commit (two blocks of consecutive rounds), and "TC" as its AggQC (the groups of a chain with BLS keys, with their highest QC): it is checked against the list of the block after its highest QC as a TC is. **Evidence carries over from `v1.17.11.46`:** `fasthotstuff.getEvidence()` shows what the paragraph on evidence below says, with one more kind, a bad proposal (see [Fast-HotStuff](fasthotstuff.md#evidence-against-faulty-validators)). The first timeout of a round goes to the leader of the next round only, the one of the list after the block of the sender's highest QC.

**MonadBFT (`monadbft`, from `v1.17.11.49`) has the same rules and the same RPC under its own name (`monadbft.propose`, `monadbft.getVotes`, `monadbft.getValidators`, `monadbft.proposals`, `monadbft.discard`) and the same two genesis keys in its `monadbft` section; its evidence is `monadbft.getEvidence()` (from `v1.17.11.50`, see [evidence](monadbft.md#evidence-against-faulty-validators)).** Read "Jolteon" below as "MonadBFT" with these differences, which come from its design:

- **The round of a header is the view of the QC it carries**, not the view of the block: a block which is proposed again is certified in a later view than its own. A block is committed by a QC of the view of the block which is one above the view of the QC it carries (a fresh block certified in its own view); the checkpoint rule counts commits by that rule (`consensus/jvals` with `OwnRound`), and a test plays the core and the rule against each other over random chains, with blocks proposed again and gaps.
- **The window of a certificate is found by what it is for, not by its view.** A QC and a vote: the window of its block. A TC: the window after the block of its high QC, or after the parent of the block of its high tip. An NEC: the window after the parent of the block it replaces. A leader of a view: the window after the parent of the block with the QC it carries. The window after a block depends on whether the QC the next block carries commits the checkpoint, so it is asked with the view of that QC (`After(block, QC view)`).
- **The leader of a view is not a function of the view** around a checkpoint: a block which carries the QC which commits a checkpoint has the new list in effect, and a block of the same view which follows a TC and carries an older QC has the old one. Two validators can disagree on who leads such a view for a time; it is a cost in liveness (the view fails and the next one is taken), never in safety, because every certificate is checked against the window of its own anchor. The leader of a proposal is taken from its own parent and QC.
- **A TC is made by attempts.** The timeouts are judged by the window of the highest QC (or tip) which they name. If some of the signers are not in that window, the TC is made of the timeouts the window has (and none of a higher QC or tip, which would make another TC), from the highest attempt down, and only when they hold a quorum in every list.
- **Votes before their block wait** (up to 256, a share for each validator), a proposal whose parent is not here waits and is checked when the parent comes (32, a share for each validator), a certificate of a block this node does not have asks the validator which sent it for the block, and a QC or a proposal on a branch which the final block is not on is not taken.
- **Another encoding of "no vote" is refused in every engine with votes** (from `v1.17.11.49`): an empty vote followed by an empty key or proof which is not nil decodes and encodes to the same bytes, so the check of the one encoding does not refuse it; it counts as a vote field now (a key without a vote), as it does in `jolteon`, `chainedhotstuff` and `fasthotstuff`.
- **The extra data has trailing optional fields** (the vote, the key and its proof, the checkpoint), so the decoder takes an item after the seal which it refused before: `ExtractMonadExtra` encodes the extra again and compares, and refuses what is not the one encoding; the seal hash and the signer are made through it.

**TLDR:** the same votes and the same RPC (`jolteon.propose`, `chainedhotstuff.propose`, ...), but the list of validators changes at a **checkpoint** header every `epoch` blocks, by at most one validator, and the change counts only once the checkpoint is committed. Until then a certificate needs a quorum of the old list **and** of the new one. It is a rule of the chain: every node of the network has to run a release which has it, and the keys are in the genesis from block 0.

A validator which signed two blocks, or two votes, of a round is shown by `jolteon.getEvidence()` / `chainedhotstuff.getEvidence()` / `fasthotstuff.getEvidence()` / `monadbft.getEvidence()` (see [evidence](jolteon.md#evidence-against-faulty-validators), and [MonadBFT](monadbft.md#evidence-against-faulty-validators) for its two signatures); nothing is done to it by the chain, and these votes are how the others remove it.

### Switch it on

In the `jolteon`, `chainedhotstuff` or `fasthotstuff` section of the genesis of a **new** chain:

```
"jolteon": { "validators": [...], "block-period": 1, "round-timeout": 2000, "validator-vote-block": 1, "epoch": 30000 }
```

- `validator-vote-block` is the first block which may carry a vote (at least 1). `epoch` is the number of blocks between two checkpoints (0 or no key: 30000; at least 8). The first checkpoint is the first multiple of `epoch` at or after `validator-vote-block`.
- The genesis has at least four validators (a chain of fewer could not drop one and keep the quorum arithmetic below).
- **A chain which has blocks cannot get, lose or change the two keys**: the node refuses to start (the lists of the checkpoints come from them). A chain which has none of them is byte for byte what it was before: the headers, the hashes and the state roots do not change.
- A chain with `bls-keys` can vote too: a vote to add a validator carries its BLS key and the proof (`jolteon.propose("0x<address>", true, key, proof)`, with what `jolteon.blsKey` shows on the new node).

### Voting

```
jolteon.propose("0x<address>", true)     // add; false: drop
jolteon.proposals                        // what this node votes for
jolteon.discard("0x<address>")           // stop voting
jolteon.getVotes("latest")               // the open votes since the last checkpoint
jolteon.getValidators("latest")          // the list in effect for the next block
jolteon.status                           // validators (in effect), and pending: the list of an uncommitted checkpoint
```

- A validator puts one vote in the header of a block **it proposes**; `propose` is kept in memory, a restart forgets it.
- A vote counts from the last checkpoint (the votes are dropped at the checkpoint, and a validator casts them again). The first vote which makes **more than half of the list** (3 of 4, 3 of 5) is the change of the epoch; a later one waits for the next epoch. A change which would leave fewer than four validators is not made.
- **The votes go with the blocks which are certified.** The votes for a block go to the leader of the next round: the block of the validator before a stopped one is never certified, and a vote in it is lost. With one validator down, a vote of its predecessor in the list is never counted.

### The checkpoint, and the two lists

- The header of the checkpoint carries the list of the epoch. It is the list before, with the change which passed in the epoch, **if the checkpoint before is committed** (in the chain of that header): if not, the list does not change.
- The new list is *pending* until its checkpoint is committed (two blocks of consecutive rounds above it in Jolteon, three in chained HotStuff). While it is pending, the **QC and the TC** need a quorum in the old list **and** in the new one, and the leaders come from the old one. Then the new list is in effect.
- Why two lists: two different changes of one list (drop A, drop B) have no honest validator in common in general, so a quorum of one could not stop a quorum of the other. A quorum of both can.
- A node which is **voted in** starts its core when a checkpoint with it is the head of its chain, before the commit, and signs and counts from then on. Start it first: synced, mining, connected to the validators, and **static or trusted** (the peer dropper of the node may drop a peer which is neither). **A joiner has no rail against a lost safety file:** the check which refuses to start a validator without its safety data (`checkSafety`) is for the validators of the genesis, because a joiner which starts for the first time has none and cannot be told from one which lost it. Never delete or restore from a backup the data directory of a validator which joined by vote: with the file gone it can vote twice in a round.
- A validator which is voted out stops counting when the checkpoint is committed. It follows the chain as a node which is not a validator.

### Limits

- One change an epoch. A vote which passes becomes pending at the next checkpoint (up to one `epoch` of blocks away) and is in effect when that checkpoint is committed, a few blocks later; with the default of 30000 blocks that is hours or days. Choose `epoch` for how often you want to change the validators.
- A checkpoint changes the list only if the checkpoint before it is committed: a chain which could not commit for a whole epoch (no quorum) changes nothing at its next checkpoint, and the votes are cast again.
- A certificate which this node cannot place (its block is not known: a TC whose highest QC is a block of a branch this node did not see) is not taken until the node has the block, which it asks for.
- **A node which was off for long** has no way to know which keys were dropped since: give it a recent block with `--eth.requiredblocks <number>=<hash>` from a source you trust. The `sealed block stays` rule of QBFT and HotStuff does not apply: the head of a chained engine can move to a sibling block.
- **With four validators, adding a fifth needs all four to be up at the checkpoint.** The checkpoint block is certified by a quorum of the old list (3 of 4) and of the new one (4 of 5), and the new validator starts its core only when the checkpoint is the head, which needs that certificate: so all four old validators have to sign it. If one is down, the chain waits for it. From five validators on the arithmetic leaves room (a change from 5 to 6 needs 4 of 5 and 4 of 6).
- **Old keys:** a window is certified by the validators of two lists, and two windows which are two changes apart share no validator by counting; they are kept apart by the final block (a certificate for a block which does not descend from it is refused, and the head never goes back below it). A node with no final block yet (a new node) trusts what its peers say until it has one: give it `--eth.requiredblocks` (below). This is the usual long range limit of a chain whose validators change.
- **Bounds, not zero cost:** a vote for a block the node does not have waits (32 at most, one request for the block for each hash every 500 ms; with `relay` the request goes to every validator), a block which waits for its parent or for the block of its TC waits (32 at most), and a block asked for is expected for a minute. A validator more than 128 rounds behind has its timeouts dropped until it has synced. A member can fill the table of blocks asked for with made up hashes (the signature of a vote or a QC cannot be checked without its block, so a timeout which names a block this node does not have is asked for before anything else of it is checked): an entry is kept for a minute, so a member which sends about 128 such timeouts a minute keeps it full, and then a block which was really asked for is not kept unless a waiting block names it as its parent. It costs traffic and, for a node which is behind, the fetch of blocks through the engine (the normal sync is another path), and no safety. In Fast-HotStuff this is new with the votes (the engine asked for no block before); it is the same as in Jolteon.
- A header with a TC whose highest QC is of a block this node does not have is an unknown ancestor: it is taken again when the block is there. A batch which has the block in it is checked as the headers one by one.
- Votes are not weighted, and nothing drops a validator which is down.
- **No cryptographer has read** the construction of the two lists (the rules are in `consensus/jvals` and `consensus/jcert`, the argument is in the tests: `TestQuorumOverlapOfNeighboursAndSiblings`).
