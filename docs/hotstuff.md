# HotStuff consensus

**TLDR:** `hotstuff` is a proof of authority engine with a fixed set of validators and deterministic finality, in the family of HotStuff (Yin, Malkhi, Reiter, Gueta, Abraham, PODC 2019): one leader per view, the validators vote to the leader (not to each other), the leader makes a quorum certificate (QC) of the votes and sends it, in three phases. It is the basic form, with one block per height: not the pipelined (chained) form. It is chosen by the `hotstuff` key of the genesis config. The header is the one of [QBFT](qbft.md) under a digest of its own. Validators cannot be added or removed by vote.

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
- **The validators have to be peers of each other** (static or trusted peers, a full mesh): the votes go to the leader only, and are not passed on. A vote to a validator which is not a peer is lost, and the view changes.
- The messages go over the capability `hotstuff/1`.
- The safety data (below) is the file `hotstuff-safety` in the data directory of the node. Do not delete it while the node is a validator. If the file exists and cannot be read, the validator does not vote at that height (it votes again at the next one). A node without a data directory keeps it in memory only, and says so in its log.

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
- **safeNode:** a replica votes for a proposal if it is not locked, or the block is the one of its lock, or the proposal has the prepare QC **of this block** of a view above the lock. The QC has to be for the proposed block: a justification for another block would let a leader replace a block which was decided.
- After a view change the leader waits for a quorum of NEW-VIEW messages and proposes the block of the highest prepare QC among them (with the QC), or its own block if there is none. A QC has a hash only, so the NEW-VIEW has the block with it.
- A validator which sees `F+1` TIMEOUT messages for views above its own goes to the smallest of them: at least one honest validator timed out there.
- A proposal is executed before a validator votes for it. A block which is proposed for the first time names its leader as the coinbase; one which is proposed again keeps the coinbase of its first leader.
- A block which is proposed again is taken as its proposer made it: the hash says nothing about the seals, the round or the body, so the proposer empties the seals and the round, and refuses a NEW-VIEW whose body is not the one of the header. Releases before `v1.17.11.23` sent it on as it came, and one faulty validator could make every proposal of a height invalid.
- **Safety data.** Before a vote leaves the process the validator writes what it voted (height, view, phase, hash), its prepare QC with the block and its lock with the block, to a file (written, flushed, renamed over the old one). If it cannot, it does not vote. After a restart it takes them back and starts in a view above the last it voted in, so it never votes twice in a view.
- The views are bounded: a view above 2^32-1 is refused, a validator has at most eight NEW-VIEW and TIMEOUT messages of a height kept, a QC has at most one signature of each validator.

## What it is not

- **Not pipelined.** One block is decided before the next is proposed. The latency is seven message delays (QBFT: three). What it has is the linear count of messages in a view: `O(N)`, against `O(N^2)`. The chained form, the two-phase forms (HotStuff-2, Jolteon, Fast-HotStuff) and MonadBFT are for later: they need the node to build blocks on uncommitted ones.
- **Validators cannot be added or removed by vote**, and cannot come from a contract.
- Votes do not name the chain id: a vote signs the phase, the height, the view and the hash of a block, and the hash covers the parent, so it is a vote of this chain only.
- Votes are ECDSA signatures in a list, not a BLS aggregate: a QC is `Q` signatures of 65 bytes, as the seals of the header.
- No accountability, no interoperability with other HotStuff software (the messages and the header are Smilo's own).
- A validator which is not a peer of the leader is not heard. Not tested with a partial mesh.
- A block is executed once for the vote, once when it is inserted, and once more by the leader which built it.
- A large block is sent in every NEW-VIEW which has its QC: the leader receives `Q` of them.

## Tests

- `consensus/hotstuff/core`: networks of 1, 4, 5 and 7 validators with real signatures: the happy path, a silent leader, a locked block which the next leader must propose again, a prepare QC with no lock, a proposal which does not verify, an equivocating leader, and one by one: the safeNode rule (including the justification for another block), the justification, the coinbase, the QC checks, the votes, the leader's NEW-VIEW handling, the safety data (a vote is not sent when it cannot be saved, a restart keeps the lock and the last vote), the timeouts and the bounds. Each rule was removed by hand to see that a test fails.
- `consensus/hotstuff/backend`: the proposal is executed, the header rules on a real chain, the safety file, the send to the leader.
- `consensus/e2e`: four `geth` processes.
