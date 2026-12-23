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
- The validators have to be **connected** through each other (static or trusted peers); they need not all be peers of each other. In a full mesh a vote goes to the leader only; a validator which is not a peer of the leader sends to its peers, and they pass it on. Proposals and certificates are passed on by every validator, full mesh or not: a view costs `O(N)` vote messages and up to `O(N^2)` messages of proposals and certificates. A node which is not a validator passes nothing on.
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
- **A block which is proposed again** is taken as its proposer made it. The hash says nothing about the seals, the round or the body, so the leader empties the seals and the round, and refuses a NEW-VIEW whose body is not the one of the header: without that one faulty validator could make every proposal of a height invalid. Releases before `v1.17.11.23` sent it on as it came.
- A validator which sees `F+1` TIMEOUT messages for views above its own goes to the smallest of them: at least one honest validator timed out there.
- A proposal is executed before a validator votes for it. A block which is proposed for the first time names its leader as the coinbase; one which is proposed again keeps the coinbase of its first leader.
- **Safety data.** Before a vote or a proposal leaves the process the validator writes it to a file: what it voted (height, view, phase, hash), its prepare QC with the block, its lock with the block, and what it proposed (view, hash). The file is written, flushed and renamed over the old one. If it cannot be written, nothing is sent. After a restart the validator takes it back and starts in a view above the last it voted or proposed in, so it never votes twice in a view and never leads a view with two blocks.
- The views are bounded: a view above 2^32-1 is refused, a validator has at most eight NEW-VIEW and TIMEOUT messages of a height kept, a QC has at most one signature of each validator.

## BLS certificates

From the block `bls-block` on, the votes are BLS signatures and a certificate is **one signature of 96 bytes and a bitmap** of who signed, instead of a list of signatures of 65 bytes each. The committed seals of the header are the same pair. Without the key `bls-block` nothing changes.

```
"hotstuff": {
  "epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": 2000,
  "bls-block": 1000000,
  "bls-keys": {
    "0x<validator>": { "key": "0x<48 bytes>", "proof": "0x<96 bytes>" }
  }
}
```

**Switching a running chain on:**

1. On each validator: `geth hotstuffblskey --chainid <id> <datadir>/geth/autonitykeys` prints its entry (or `hotstuff.blsKey()` on the console of the running node).
2. Put the entries of **all** validators into `bls-keys`. `bls-block` has to be above the head, and at least 1.
3. Stop each node, run `geth init` with the changed genesis file, start it. Every node has to have it before the block.

**Rules:**

- **A validator of the set without a key stops the chain at `bls-block`:** the first block of the certificates cannot be made. The node logs `validators have no key in "bls-keys"` at its first height and every hundredth before. A validator which is added [by vote](validator-voting.md) before `bls-block` needs its entry too (a vote to add one is only taken with its key, also before the block). While the head is below `bls-block` the entries can still be changed.
- After `bls-block` the entries, `bls-block` and `epoch` cannot change. A new validator comes with its key in the vote: `hotstuff.proposeWithKey("0x<address>", true, key, proof)` with what `hotstuff.blsKey()` gives on the new node.
- The key is the BLS key in `<datadir>/geth/autonitykeys`, which the node makes at its first start. With `--nodekey` it is that file's only while it was saved with the same node key. A node whose key is not the registered one signs nothing and logs `the BLS key of this node is not the one registered for its address`.
- **To change the key of a validator** drop it by vote and add it again with the new one. There is no vote which changes a key.
- Each key comes with a proof over the chain id and the address: a validator cannot register the key of another, or a key made from the keys of others.

**What is in a header from `bls-block` on:** a digest of its own, the validators, the vote with key and proof, at an epoch block and at `bls-block` the keys of all validators, the round, the aggregate and the bitmap. Bit `i` is the validator number `i` of the list in the header of the parent. The hash of the block leaves the aggregate and the bitmap out. A node of an older release refuses the first such header.

The messages between validators keep their ECDSA signature (it says who sent them); the vote inside is the BLS signature, and a leader signs its proposal with its BLS key too.

## Evidence against faulty validators

On a chain with BLS certificates, from `bls-block` on, a node keeps the proof when it sees a validator sign two things where an honest one signs one:

```
hotstuff.getEvidence()     // on the console or over RPC, newest last
```

- `proposal`: a leader proposed two blocks in one view.
- `vote`: a validator voted for two blocks in one phase of a view.
- `certificate`: two certificates of one phase of a view; who signed both is named.

Each entry has the two signatures and what is needed to check them against the validators' keys of that height (`Evidence.Check` in `consensus/hotstuff/core`), so it proves the fault to someone who did not see it. **Nothing is done to the validator:** no penalty, no automatic removal. The others can [vote it out](validator-voting.md).

What it does not catch:

- Only what reaches this node. Proposals are passed on, so most validators see both; votes go to the leader, so a double vote is seen only by the leader, and only if both reach it in the view.
- A double COMMIT vote is checked only when the node has the other block.
- Signatures of different views are not compared: voting for two blocks in two views is allowed (the lock decides).
- A validator which ran two nodes with one key, or started again with `hotstuff-rejoin`, can produce true evidence against itself. It did sign both.
- The node keeps at most 256 entries, 16 naming the same validators.

## A lost or stale safety file

A validator which forgot what it voted can vote again, and with one faulty validator among four that is enough to commit two blocks of one height. The node does this about it:

- **Run validators with `--gcmode archive`.** Without it a crash can put the head of the chain back, and a validator whose safety file is above its head waits (below).
- **The file names its chain and its key** (the genesis hash and the address). The file of another chain or another key counts as no file.
- **The file is gone and the chain has blocks:** a validator of the head does not start, and on a chain whose validators vote (`validator-vote-block`) also a node which is not one and had a safety file for this key before (it may be one at the next height) (`hotstuff: the chain has blocks, but the safety data of this validator ... is missing`). Restore the data directory. If there is nothing to restore, and the operator accepts the risk, create the empty file `hotstuff-rejoin` next to where `hotstuff-safety` belongs (`<datadir>/geth/`) and start again. It works once: the node removes it. It does nothing to a file which is there and not ahead of the chain.
- **A node which starts without the file** otherwise writes an empty one, and notes in its chain database that this key has one, so a later loss shows. The note names the key: a data directory copied to a node with another key is not taken for a lost file.
- **Moving a validator key to another node:** copy `hotstuff-safety` with it, from the node which is stopped. Without it the new node refuses to start once it has blocks. Never run two nodes with one key.
- **The file is of a higher height than the chain** (the head went back: a crash without archive mode, a copy of older chain data, `debug.setHead`): the validator neither votes nor proposes until the chain is at that height again, and leaves the file as it is. If more than a third of the validators are in this state at once the chain stops, because nobody else can decide the heights again. `hotstuff-rejoin` is the way out here too.
- **The file exists and cannot be read:** the validator does not vote or propose at that height, and writes a new one at the next.
- **The whole data directory is removed or restored from an old copy:** this can not be seen by the node, when the chain data went back with the file. Do not start a validator from an old copy of its data directory.
- A node without a data directory keeps the safety data in memory only, and says so in its log.

**Upgrading a running chain:** a validator which has not voted since the chain started (it has no file) does not start with this release, once. Create `hotstuff-rejoin` for it.

## What it is not

- **Not pipelined.** One block is decided before the next is proposed. The latency is seven message delays (QBFT: three). Its votes are linear in the number of validators: `O(N)`, to the leader, where a QBFT validator sends its votes to all. Its proposals and certificates are not: every validator passes them on, which is what serves a partial mesh, so a view still costs up to `O(N^2)` messages, and a proposal carries the block. The chained form of the paper is an engine of its own, [Chained HotStuff](chainedhotstuff.md), and so are [Jolteon](jolteon.md), [Fast-HotStuff](fasthotstuff.md) and [MonadBFT](monadbft.md).
- The validators cannot come from a contract ([votes](validator-voting.md) can change them).
- Votes do not name the chain id: a vote signs the phase, the height, the view and the hash of a block, and the hash covers the parent, so it is a vote of this chain only. BLS votes name the chain id and the genesis too.
- Without `bls-block` votes are ECDSA signatures in a list, not a BLS aggregate: a QC is `Q` signatures of 65 bytes, as the seals of the header.
- No penalty for a faulty validator: with BLS certificates there is [evidence](#evidence-against-faulty-validators), without them there is none. No interoperability with other HotStuff software (the messages and the header are Smilo's own).
- A partial mesh costs time and messages: each hop adds a delay, and what is passed on is sent once by each validator to its peers. A validator passes on one message of a sender for each kind, view and phase, for the height it is at and up to eight views ahead.
- A block is executed once for the vote, once when it is inserted, and once more by the leader which built it.
- A proposal block above 9 MiB is refused, and the miner builds none above 8 MiB: a message is 10 MiB at most, and a block which was voted for is sent again with certificates.
- A large block is sent in every NEW-VIEW which has its QC: the leader receives `Q` of them.

## Tests

- `consensus/hotstuff/core`: networks of 1, 4, 5 and 7 validators with real signatures: the happy path, a silent leader, a locked block which the next leader must propose again, a prepare QC with no lock, a proposal which does not verify, an equivocating leader, and one by one: the safeNode rule (including the justification for another block), the justification, the coinbase, the QC checks, the votes, the leader's NEW-VIEW handling, the safety data (a vote is not sent when it cannot be saved, a restart keeps the lock and the last vote), the timeouts and the bounds. Each rule was removed by hand to see that a test fails.
- `consensus/hotstuff/backend`: the proposal is executed, the header rules on a real chain, the safety file, the refusal of a validator which lost it, the send to the leader.
- `consensus/e2e`: four `geth` processes, also connected in a line (every height decided in view zero, whoever leads); a leader which is killed after it saved its proposal and before it sent it, a validator which is killed after it saved its COMMIT vote with one other validator down (a `geth` built with the tag `faulty`, `HOTSTUFF_CRASH`), a chain which switches to BLS certificates and votes a validator in with its key, and a leader which proposes two blocks in one view, whose proof the others show over RPC. The first of the two fails when the saved proposal is ignored: the restarted leader then decides the height in view zero.
- **The test plan of #216**, all in `consensus/hotstuff/core` unless said:
  - *Golden vectors* (`golden_test.go`, `core/types/hotstuff_golden_test.go`): the hash and the RLP of every message, the vote and seal data, the QC and the header (`hotstuff` and `hotstuff-bls`) of fixed keys. They were made on the code of `v1.17.11.24` and run unchanged on this one. A change of the wire format or of a header hash fails them: it needs a fork gate.
  - *Fuzz tests* (`fuzz_test.go`, `core/types/hotstuff_fuzz_test.go`, `blscert/bench_test.go`): the decoders of the headers and certificates, the BLS aggregate and its signer set, and the whole message handler (`FuzzHandleMessages`: signed envelopes of every code in any order and from any validator; the view never goes back, and no validator votes for two blocks in one phase of a view). Each ran 30 seconds (the message handler 2 minutes, 1.05 million runs) with no finding; CI runs the seeds only (`go test`). **A limit:** the fuzzer does not notice if the check "do not vote twice" in `votes.go` is removed, because that check matters only after a restart, which `safety_test.go` covers (the rule was removed by hand to see that a test fails).
  - *Benchmarks* (`go test -run xxx -bench Jolteon ./src/blockchain/smilobft/core/types/` and `go test -run xxx -bench . ./src/blockchain/smilobft/consensus/hotstuff/blscert/`; the other benchmarks of `core/types` are older and one of them panics; one thread of an i7-11800H, another run on the same machine gave 10 to 20% less): verifying a QC of ECDSA signatures takes 0.17 ms with 4 validators (239 bytes), 4.0 ms with 100 (4.5 KB) and 43 ms with 1000 (44.7 KB); a timeout certificate 0.36, 8.3 and 78 to 94 ms (455 bytes, 9.2 KB, 91 KB). A BLS aggregate certificate takes 0.82 ms with 4 validators (97 bytes), 0.88 ms with 100 (109 bytes) and 1.2 ms with 1000 (221 bytes); making the aggregate of 100 signatures takes 5 ms and of 1000 54 ms. Past a few hundred validators the ECDSA list is the cost of a view (and the size of every proposal), and `bls-block` is what keeps it flat.
  - *Twins* (`twins_test.go`): four validators and a twin of one of them (the same key on a second node, which proposes another block when it leads), 30 random partitions with 5% of the messages lost, then the partitions end. It checks that the three honest validators decided the same block at every height and that the chain goes on. `TWINS_SEEDS` sets the number of seeds (3 by default), `TWINS_SEED` runs one. It runs on real time, so a run is not repeatable bit by bit; a failure prints the seed. Seeing that it fails: with the quorum of the QC set to half of the validators it fails ("decided different blocks").
  - *A long run with losses* (`longrun_test.go`): 8% of the messages lost, the others late by up to 60 ms (one in ten by 100 to 400 ms), one validator stopped and started again every 6 to 16 seconds, the decisions compared every second and a block needed in every window of 30 seconds. 20 seconds by default (shorter than the window, so only the agreement, and five more blocks once the network is whole, are checked then; the window check needs a run of a minute or more); `HOTSTUFF_LONG_RUN=15m` for a long one (a failure prints its seed and where every validator is; `HOTSTUFF_LONG_WIRE=1` prints every message). **What it showed:** with a stop every 2 to 6 seconds and views of up to 5 seconds, about half of the runs had a window of half a minute without a block, once 22 failed views at one height with all four validators up. A network of four has no spare validator: while one is stopped or has just started in a view of its own, one lost message fails a view, and a failed view lasts its timeout (`RequestTimeout` plus 2^view seconds, up to `MaxTimeout`). With a stop every 6 to 16 seconds and views of at most 2 seconds, 12 of 12 runs of 4 minutes had no such window, and two runs of 15 minutes (74 and 70 stops) decided 385 and 397 heights with none. So: after a restart a chain of four validators with a lossy network can wait several views; a chain which restarts validators often needs a lower `MaxTimeout` or more validators than four.
  - *Faulty validators* (`fault_on.go`, build tag `faulty`, `go test -tags faulty ./src/blockchain/smilobft/consensus/hotstuff/core/`): `HOTSTUFF_FAULT` is `silent-leader` (no proposal when it leads), `withhold-votes` (no vote), `invalid-proposal` (a proposal whose state root is wrong, correctly signed) or `stale-qc` (a NEW-VIEW without the highest QC). Four validators, one faulty (the leader of view 0 of the first height), the other three decide the same blocks and no block with the root of the invalid proposal is committed: a silent or invalid leader costs its view (the block is decided in view 1 or later), withheld votes cost nothing (three votes are a quorum: decided in view 0), and a NEW-VIEW without the highest QC does not break the lock (the block of the prepared QC is decided). The hooks are not in a release build (`fault_off.go` has no fault, only a hook which sends the message as it is), and `HOTSTUFF_EQUIVOCATE` and `HOTSTUFF_CRASH` are as before. `consensus/e2e` runs the four on real `geth` processes with `make test-e2e-faulty` (also CI).
  - *Outside the project:* an **external review** of the consensus code before a chain holds value cannot be done inside the project; it is not a test, and no chain is live. The Twins test shows no safety failure on the seeds it ran; that is evidence and not a proof, and it finds a fault of the quorum but was not shown to find a removed lock check (see [Chained HotStuff](chainedhotstuff.md#tests): the lock rules have tests of their own).
