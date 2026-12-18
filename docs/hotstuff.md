# HotStuff consensus

**TLDR:** `hotstuff` is a proof of authority engine with deterministic finality, in the family of HotStuff (Yin, Malkhi, Reiter, Gueta, Abraham, PODC 2019): one leader per view, the validators vote to the leader (not to each other), the leader makes a quorum certificate (QC) of the votes and sends it, in three phases. It is the basic form, with one block per height: not the pipelined (chained) form. It is chosen by the `hotstuff` key of the genesis config. The header is the one of [QBFT](qbft.md) under a digest of its own. The validators are the ones of the genesis, and can be changed [by vote](validator-voting.md).

## Switch it on

The genesis is the one of QBFT, with the key `hotstuff` and the digest of HotStuff. `geth qbftextradata` makes the `extraData` (the extra data of the header of both engines is the same).

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "hotstuff": { "epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": 2000 }
  },
  "extraData": "<the output of geth qbftextradata>",
  "mixHash": "0x000000000000000000000000000000000000536d696c6f20486f745374756666",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `block-period`, `request-timeout`, `policy`: as in QBFT. The first view waits `request-timeout`, each next one `2^view` seconds more, up to 60 seconds.
- Every validator starts with `--mine` and its key as the node key.
- The validators have to be **connected** through each other (static or trusted peers); they need not all be peers of each other. In a full mesh a vote goes to the leader only, so a view costs `O(N)` messages. A validator which is not a peer of the leader sends to its peers, and they pass it on; then a view costs more. A node which is not a validator passes nothing on.
- The messages go over the capability `hotstuff/1`.
- The safety data (below) is the file `hotstuff-safety` in the data directory of the node. Do not delete it while the node is a validator, see "A lost or stale safety file".

## How it works

```
view v of height h, leader(v), N validators, quorum Q = ceil(2N/3)

PROPOSE    leader -> all     the block B, and after a view change the prepare QC of B
PREPARE    replica -> leader a vote, if the proposal is safe (see below) and B executes
PRECOMMIT  leader -> all     the QC of the PREPARE votes   | replica -> leader: vote
COMMIT     leader -> all     the QC of the PRECOMMIT votes | replica LOCKS on it, votes
DECIDE     leader -> all     the QC of the COMMIT votes: the block is final
NEW-VIEW   (timeout) replica -> leader of the next view: its prepare QC with the block
TIMEOUT    (timeout) replica -> all: the view it entered
```

- A vote signs the phase, the height, the view and the hash of the block. The COMMIT vote is the committed seal of the header (the signature of the hash of the header with the view as the round): the seals of the COMMIT QC are the seals of the block.
- **Passing on.** A validator which handles a PROPOSE, a QC or a TIMEOUT gossips it. A VOTE and a NEW-VIEW for another leader are sent on to the leader, or to the peers when the leader is not one; so is a message the validator could not handle itself. The signature of the sender is in the message, so passing on cannot forge it.
- **safeNode:** a replica votes for a proposal if it is not locked, or the block is the one of its lock, or the proposal has the prepare QC **of this block** of a view above the lock. The QC has to be for the proposed block: a justification for another block would let a leader replace a block which was decided.
- After a view change the leader waits for a quorum of NEW-VIEW messages and proposes the block of the highest prepare QC among them (with the QC), or its own block if there is none. A QC has a hash only, so the NEW-VIEW has the block with it.
- A validator which sees `F+1` TIMEOUT messages for views above its own goes to the smallest of them: at least one honest validator timed out there.
- A proposal is executed before a validator votes for it. A block which is proposed for the first time names its leader as the coinbase; one which is proposed again keeps the coinbase of its first leader.
- **Safety data.** Before a vote or a proposal leaves the process the validator writes it to a file: what it voted (height, view, phase, hash), its prepare QC with the block, its lock with the block, and what it proposed (view, hash). The file is written, flushed and renamed over the old one. If it cannot be written, nothing is sent. After a restart the validator takes it back and starts in a view above the last it voted or proposed in, so it never votes twice in a view and never leads a view with two blocks.
- The views are bounded: a view above 2^32-1 is refused, a validator has at most eight NEW-VIEW and TIMEOUT messages of a height kept, a QC has at most one signature of each validator.

## A lost or stale safety file

A validator which forgot what it voted can vote again, and with one faulty validator among four that is enough to commit two blocks of one height. The node does this about it:

- **Run validators with `--gcmode archive`.** Without it a crash can put the head of the chain back, and a validator whose safety file is above its head waits (below).
- **The file names its chain and its key** (the genesis hash and the address). The file of another chain or another key counts as no file.
- **The file is gone and the chain has blocks:** a validator of the head, and a node which had a safety file before (validator or not, it may be one at the next height), does not start (`hotstuff: the chain has blocks, but the safety data of this validator ... is missing`). Restore the data directory. If there is nothing to restore, and the operator accepts the risk, create the empty file `hotstuff-rejoin` next to where `hotstuff-safety` belongs (`<datadir>/geth/`) and start again. It works once: the node removes it. It does nothing to a file which is there and not ahead of the chain.
- **A node which starts without the file** otherwise (at the genesis, or a node which never had one and is not a validator) writes an empty one, so a later loss shows.
- **Moving a validator key to another node:** copy `hotstuff-safety` with it, from the node which is stopped. Without it the new node refuses to start once it has blocks. Never run two nodes with one key.
- **The file is of a higher height than the chain** (the head went back: a crash without archive mode, a copy of older chain data, `debug.setHead`): the validator neither votes nor proposes until the chain is at that height again, and leaves the file as it is. If more than a third of the validators are in this state at once the chain stops, because nobody else can decide the heights again. `hotstuff-rejoin` is the way out here too.
- **The file exists and cannot be read:** the validator does not vote or propose at that height, and writes a new one at the next.
- **The whole data directory is removed or restored from an old copy:** this can not be seen by the node, when the chain data went back with the file. Do not start a validator from an old copy of its data directory.
- A node without a data directory keeps the safety data in memory only, and says so in its log.

**Upgrading a running chain:** a validator which has not voted since the chain started (it has no file) does not start with this release, once. Create `hotstuff-rejoin` for it.

## What it is not

- **Not pipelined.** One block is decided before the next is proposed. The latency is seven message delays (QBFT: three). What it has is the linear count of messages in a view: `O(N)`, against `O(N^2)`. The chained form, the two-phase forms (HotStuff-2, Jolteon, Fast-HotStuff) and MonadBFT are for later: they need the node to build blocks on uncommitted ones.
- The validators cannot come from a contract ([votes](validator-voting.md) can change them).
- Votes do not name the chain id: a vote signs the phase, the height, the view and the hash of a block, and the hash covers the parent, so it is a vote of this chain only.
- Votes are ECDSA signatures in a list, not a BLS aggregate: a QC is `Q` signatures of 65 bytes, as the seals of the header.
- No accountability, no interoperability with other HotStuff software (the messages and the header are Smilo's own).
- A partial mesh costs time and messages: each hop adds a delay, and what is passed on is sent once by each validator to its peers. A validator passes on one message of a sender for each kind, view and phase, for the height it is at and up to eight views ahead.
- A block is executed once for the vote, once when it is inserted, and once more by the leader which built it.
- A large block is sent in every NEW-VIEW which has its QC: the leader receives `Q` of them.

## Tests

- `consensus/hotstuff/core`: networks of 1, 4, 5 and 7 validators with real signatures: the happy path, a silent leader, a locked block which the next leader must propose again, a prepare QC with no lock, a proposal which does not verify, an equivocating leader, and one by one: the safeNode rule (including the justification for another block), the justification, the coinbase, the QC checks, the votes, the leader's NEW-VIEW handling, the safety data (a vote is not sent when it cannot be saved, a restart keeps the lock and the last vote), the timeouts and the bounds. Each rule was removed by hand to see that a test fails.
- `consensus/hotstuff/backend`: the proposal is executed, the header rules on a real chain, the safety file, the refusal of a validator which lost it, the send to the leader.
- `consensus/e2e`: four `geth` processes, also connected in a line (every height decided in view zero, whoever leads); a leader which is killed after it saved its proposal and before it sent it, and a validator which is killed after it saved its COMMIT vote with one other validator down (a `geth` built with the tag `faulty`, `HOTSTUFF_CRASH`). The first of the two fails when the saved proposal is ignored: the restarted leader then decides the height in view zero.
