# Chained HotStuff consensus

**TLDR:** `chainedhotstuff` is a proof of authority engine with a fixed set of validators and deterministic finality: a block is proposed in every round by the leader of the round, certified by the votes of a quorum (a quorum certificate, QC) which go to the leader of the next round, and committed when the two blocks after it, of the two next rounds, are certified too (the 3-chain rule). It is the chained form of HotStuff (Yin, Malkhi, Reiter, Gueta, Abraham, PODC 2019, [arXiv 1803.05069](https://arxiv.org/abs/1803.05069)). It is chosen by the `chainedhotstuff` key of the genesis config. **For a new chain [Jolteon](jolteon.md) commits one block sooner with the same messages:** use this engine when the rules of the HotStuff paper are what you need. It has fixed validators, certificates which are lists of signatures and no evidence of faults, as the other chained engines do (see "What is not done").

## Switch it on

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "chainedhotstuff": {
      "validators": ["0x<address of the node key of validator 1>", "0x<validator 2>", "0x<validator 3>", "0x<validator 4>"],
      "block-period": 1, "round-timeout": 2000
    }
  },
  "extraData": "0x0000000000000000000000000000000000000000000000000000000000000000",
  "mixHash": "0x000000000000000000000000000000000000536d696c6f20485320436861696e",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `validators`: the addresses of the node keys. One validator, or at least four. The quorum is `ceil(2N/3)`.
- **The leader of round `r` is the validator at the place `(r / 2) mod N` of the list:** each leads two rounds in a row. With one round each, four validators of which one is stopped would never have the certificates of three rounds in a row, and nothing would be committed.
- `block-period`: the least number of seconds between two blocks (default 1).
- `round-timeout`: how long a round may take on top of the block period, in milliseconds (default 2000). Each round in a row without a QC doubles the wait, up to 60 seconds.
- The timer of a round also doubles for each time four rounds per validator pass without a commit (up to the same 60 seconds): a round which needs a little more than the timer would else time out every other time, and no rounds in a row would be certified.
- `mixHash` must be the digest above. `extraData` is 32 bytes of vanity.
- Every validator starts with `--mine` and its key as the node key. **Run every validator with `--gcmode archive`** (see "Crash and restart"). The validators have to be peers of each other (static or trusted peers): the votes go to one validator, and the timeouts to all.
- The messages go over the capability `chainedhotstuff/1`. The safety data is the file `chainedhotstuff-safety` in the data directory: do not delete it.

## How it works

**TLDR:** the parts are Jolteon's (header, certificates, timeouts, head of the chain); the rules which make it safe are HotStuff's: a lock, and a commit of three.

```
round r, leader L_r
PROPOSE   L_r -> all     block B = [qc of the parent, tc of round r-1 (if the round was entered by it), r, transactions], signed
VOTE      replica -> L_{r+1}   signature over (r, hash of B), if the rules hold
          L_{r+1} with a quorum of votes: the QC of B; it enters round r+1 and proposes with it
TIMEOUT   a replica whose round took too long stops voting in it, and tells all: (r, its highest QC)
          f+1 timeouts make a replica time out; a quorum of them make the TC of r, which takes everyone to round r+1
```

- **The lock** is the QC in the header of the highest certified block the replica has seen: the certificate of that block's parent. It only goes up, and it is in the safety data before a vote leaves.
- **The vote rule.** A replica votes for the block of round `r` only if it did not vote or time out in `r`, the block extends the lock (its QC is of a round above the lock's, or is the locked certificate itself), and `r` is the round after the QC of the block, or the round after a TC whose highest QC is not above the QC of the block. The lock is what keeps the chain safe (the `safeNode` rule of the paper). The part about the rounds is the header rule of Jolteon, kept: without it a faulty leader could drop a certified block which is not committed yet.
- **The commit rule.** Three certified blocks, each the parent of the next, of three rounds in a row, commit the first. The engine calls `SetFinalized` for it, so the `finalized` tag of the RPC follows, two blocks behind the head. A node which does not mine has no `finalized` from the engine.
- **A node which is not a validator** follows the chain by the normal sync and has no `finalized` from the engine. Its head is the block which the header of a child certifies: when it imports a block it makes the parent of that block its head (the QC of the parent is in the header and is checked against the validators), and keeps the block itself, which has no certificate of its own yet, as a block which is not the head (`consensus.CertifiedByChild`, from `v1.17.11.37`). So its `latest` is a block behind the newest block it has, a block which only a faulty leader signed is never its head, and the head goes forward when the chain of the validators goes on (a block with a child which holds a quorum). Its receipts and the lookups of its transactions follow its head, so they are a block behind too. A validator keeps its head with the certificates it sees.
- **A commit needs four rounds in a row with a live leader** (three blocks, and the leader which makes the third certificate). With as many validators stopped as the quorum allows, two live ones are still next to each other in the list, so there are such rounds and blocks are committed. In a slow network blocks can be certified and the head move while `finalized` waits, until the longer timer (below) gives rounds in a row again.
- The header, the head of the chain (the block of the highest QC, with proposals executed as side blocks before the vote), `Seal`, and the handling of blocks and certificates which are missing are [Jolteon's](jolteon.md). The sync of the node does not start for a peer which is ahead by up to four blocks (`SyncSlack`).
- The pacemaker is Jolteon's too (timeouts to all, a TC at a quorum). The paper leaves the pacemaker open: safety does not depend on it.

## Crash and restart

The safety data has the round, what was voted and timed out, the lock, the QC the validator has, and the TC it entered the round by. A validator which has blocks and no safety file does not start: it could vote again in a round it voted in. Restore the file from a backup; if you accept the risk, create the empty file `chainedhotstuff-rejoin` next to it.

The node writes the state of its chain to disk now and then: **use `--gcmode archive`**, else a crash can bring the head back (see [Jolteon](jolteon.md), "Crash and restart").

## What is not done

The first four are open for the whole chained family, with [Jolteon](jolteon.md) (issue #218).

- **BLS aggregate QCs.** A QC is the list of the signatures, as large as the quorum. The basic [HotStuff](hotstuff.md) engine has BLS certificates, this one does not.
- **No change of the validators.** The validators of the genesis are the network for good.
- **Accountability.** Nothing checks for a validator which signed two blocks in a round.
- **A partial mesh of validators.** The engine passes no message on (the basic [HotStuff](hotstuff.md) engine does): every validator has to be a peer of every other one.
- A block holds at most 7 MiB of transactions (the miner's rule, as in go-ethereum; a proposal is one message of at most 10 MiB). A validator does not vote for a block whose time is more than ten rounds ahead of its clock.
- Not tested with a power loss during a write of the safety file. No external review.

## Tests

- `consensus/chainedhotstuff`: the tests of Jolteon's core on these rules (networks of 1, 4, 5 and 7 validators, stopped validators, restarts, the timeouts, the votes, the header rules, a real blockchain), and the rules of HotStuff one at a time: the lock (a fork below it, a child of the locked block, another block of the round of the lock, the lock taken from an older certificate and kept over a restart and written with the vote), the 3-chain with gaps in the rounds, commits with one of four validators stopped.
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the leader of every round, the QC of every block, a `finalized` block, one validator down (blocks are still committed), two down (the chain stops).
