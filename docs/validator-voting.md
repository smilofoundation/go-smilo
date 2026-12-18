# Changing the validators by vote (QBFT and HotStuff)

**TLDR:** from the block `validator-vote-block` on, the validators of a `qbft` or `hotstuff` chain add and drop validators by votes in the block headers. More than half of the current validators are needed. Without that key the validators are the ones of the genesis, for ever.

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
