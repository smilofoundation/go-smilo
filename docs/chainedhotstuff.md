# Chained HotStuff consensus

**TLDR:** `chainedhotstuff` is a proof of authority engine with a fixed set of validators and deterministic finality: a block is proposed in every round by the leader of the round, certified by the votes of a quorum (a quorum certificate, QC) which go to the leader of the next round, and committed when the two blocks after it, of the two next rounds, are certified too (the 3-chain rule). It is the chained form of HotStuff (Yin, Malkhi, Reiter, Gueta, Abraham, PODC 2019, [arXiv 1803.05069](https://arxiv.org/abs/1803.05069)). It is chosen by the `chainedhotstuff` key of the genesis config. **For a new chain [Jolteon](jolteon.md) commits one block sooner with the same messages:** use this engine when the rules of the HotStuff paper are what you need. It has fixed validators, certificates which are lists of signatures (or BLS aggregates, see below) and [evidence against validators which sign two things](#evidence-against-faulty-validators) (no penalty).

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
- `relay` (optional, default false): the validators pass messages on, for a network which is not a full mesh.
- `mixHash` must be the digest above. `extraData` is 32 bytes of vanity.
- Every validator starts with `--mine` and its key as the node key. **Run every validator with `--gcmode archive`** (see "Crash and restart"). The validators have to be peers of each other (static or trusted peers): the votes go to one validator, and the timeouts to all. With `"relay": true` they need only be connected through each other (see "A partial mesh of validators").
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

A validator which was away gets the blocks it missed from the sync of the node (the downloader and the propagation of blocks), as every node does: the engine itself asks a peer for one missing block at a time, at most every half second, which is for a gap of a few blocks and not a way to catch up. The long-run test shows it: with no sync, a run of 17 minutes had windows of half a minute without a commit and ended with the validators at height 101 and 634 (a validator which was stopped for a few seconds followed the rounds and never the blocks, so there was no quorum of up-to-date validators whenever another one was stopped); with the blocks given to a validator at its start (what the sync does), one run of 15 minutes with 138 stops committed 2242 blocks (149 a minute) with no window of half a minute without a commit.

The node writes the state of its chain to disk now and then: **use `--gcmode archive`**, else a crash can bring the head back (see [Jolteon](jolteon.md), "Crash and restart").

## A partial mesh of validators

**TLDR:** by default every validator has to be a peer of every other one. With `"relay": true` in the `chainedhotstuff` section of the genesis the validators need only be connected through each other (a line, a ring, a star), as with the basic [HotStuff](hotstuff.md) engine, and it costs more messages. The key is in the genesis, so every validator of the chain has it.

- **Without the key** nothing is passed on: a vote goes to the leader of the next round, and a proposal and a timeout to every validator. A validator which is not a peer of the one a message is for never gets it.
- **With the key** a validator passes on what it has checked. The signature of the sender is in the message (a vote and a timeout are signed, a proposal is sealed by its leader, a certificate proves itself), so passing on cannot forge it, and a message counts for the validator which signed it, not for the peer which delivered it. A signature of a key which is not a validator counts for nothing, whoever delivers it.
  - A proposal and a timeout which were checked are sent on to the peers, except the one they came from and the validator which signed them. Once for each message: the same one again only after a round timeout (a validator sends its timeout again when a link was down). Only for rounds from the one before the current to eight ahead, at most 64 different messages of one kind of one validator in a round, and at most 32 MiB of them: the count and the bytes are kept for each validator and kind, so a faulty leader with many big proposals cannot stop the votes and timeouts of its round from being passed on. A message which no validator signed (a certificate, an answer) is bounded by its bytes only.
  - A vote whose leader (of the next round) is not a peer is sent to all the peers; the one which gets it sends it to the leader when it is a peer, else on to its peers.
  - A proposal of the leader which another validator delivers is taken: the seal says who made the block. A request for a block goes to all the peers, as the validator which passed the message on may not have the block.
- **The cost.** In a full mesh the key adds up to `(N-1)(N-2)` copies of every proposal, with its block, and of the timeouts: use it when the mesh is not full. Each hop adds a delay. The validators must be static or trusted peers of the ones they pass messages to (the peer dropper), and a message goes to validators only: a sentry node in between does not pass it on.
- **Do not switch it on or off on a running chain** by changing the config of a node: validators with and without the key do not agree on who may send a message (one refuses what the other passes on; in MonadBFT a node without the key answers a message of code 11 or a vote of a peer which is not the signer with an error, which drops the peer). Start the chain with it, on every validator.
- The check of the signer is why the key is in the genesis: a node without it keeps the old rules, which refuse a message whose signer is not the peer.

## BLS aggregate certificates

**TLDR:** with `bls-keys` in the `chainedhotstuff` section of the genesis, every QC is **one BLS signature of 96 bytes and a bitmap** of who signed, and every TC is a short list of such groups, from block 1. Without the key nothing changes: the headers, the messages and the hashes of a chain are byte for byte those of the release before. It is a choice made when the chain is made: **a running chain cannot be switched** (see the limits).

```
"chainedhotstuff": {
  "validators": ["0x<validator 1>", "0x<validator 2>", "0x<validator 3>", "0x<validator 4>"],
  "block-period": 1, "round-timeout": 2000,
  "bls-keys": {
    "0x<validator 1>": { "key": "0x<48 bytes>", "proof": "0x<96 bytes>" },
    "0x<validator 2>": { "key": "0x<48 bytes>", "proof": "0x<96 bytes>" }
  }
}
```

**To make a chain with it:**

1. On each validator: `geth hotstuffblskey --chainid <id> <datadir>/geth/autonitykeys` prints its entry. (the RPC method `chainedhotstuff_blsKey` gives the same, but only on a node of a chain which has `bls-keys` already; the console has no helper for it, so call it as `web3.currentProvider.send({method: "chainedhotstuff_blsKey", params: [], jsonrpc: "2.0", id: 1})` or over HTTP)
2. Put the entries of **all** the validators into `bls-keys`: exactly one for each validator, no more, no key twice. The genesis is refused otherwise, and a node does not start on it.
3. Every validator starts with `--mine`, as before. The key is the BLS key in `<datadir>/geth/autonitykeys`, which the node makes at its first start. A node whose BLS key is not the registered one signs nothing and logs `the BLS key of this node is not the one registered for its address`: it is as a validator which is down.

**What changes:**

- **A QC** is `Agg` (the aggregate of the votes of a quorum) and `Signers` (a bitmap over the validators of the genesis, in their order) in place of the list of signatures. **A TC** is `Groups`: the timeouts of a quorum of validators, one group for each round of the highest QC which a validator had, in the order of those rounds; each group is one aggregate and a bitmap, and the groups do not share a validator. A TC has at most one group for each validator, and in practice two or three.
- **A vote and a timeout name their signer.** An ECDSA signature gives back the address which made it, a BLS signature does not. The message has the address of the signer and the signature is checked against the key registered for it. A vote which names another validator is refused before it takes a place: it costs the validator it names nothing. Without `relay` a vote which names another validator than the peer which sent it is refused before the pairing; the explicit zero address written as the signer (a second encoding of a message of a chain without the keys) is refused as a bad message.
- **The seal of the proposer** stays an ECDSA signature of the leader, as before: the block has its coinbase and its signer.
- **Both forms are never accepted on one chain.** A QC with signatures on a chain of aggregates (and the reverse) is refused, as is one with both, or with an empty field instead of none (it would be a second encoding of the same QC).
- **The signatures cannot be taken from one place to another:** the message of a vote and of a timeout holds a domain of this engine, the chain id and the hash of the genesis, so a signature of a validator of the other chained engine, or of another chain, or of the basic HotStuff engine with the same key, counts for nothing. Each key comes with a proof of possession (over the chain id and the address), so a validator cannot register the key of another or a key made out of the keys of others (rogue key).
- The safety data a validator loads at its start is checked as a message would be: a file with QCs of the other form is refused, and the validator does not take part (it logs why).

**What it costs, measured** (one thread of an i7-11800H, `go test -run xxx -bench . ./src/blockchain/smilobft/consensus/jcert/`; the numbers of the ECDSA form are from the same run):

- *A QC in the header (the size of its RLP, and the time to check it):* with 4 validators 136 bytes and 0.81 ms in BLS, 239 bytes and 0.16 ms in ECDSA; with 100 validators 149 bytes and 0.87 ms, against 4.5 KB and 3.6 ms; with 1000 validators 263 bytes and 1.2 ms, against 44.7 KB and 37 ms. It is in every block.
- *A TC of a quorum with two groups:* 347 bytes and 2.4 ms with 4 validators, 386 bytes and 2.6 ms with 100, 727 bytes and 3.2 ms with 1000 (one pairing for each group, and one for its QC; the usual TC has two or three groups. A TC is checked for its form, its signers and its quorum before any pairing, so a TC of many groups of too few validators costs a bitmap for each group). The TC of signatures was measured at 0.36, 8.3 and 78 to 94 ms (455 bytes, 9.2 KB, 91 KB) in [HotStuff](hotstuff.md#tests).
- ***One vote costs more in BLS.*** The leader of the next round checks each vote: 0.83 ms in BLS, 0.055 ms in ECDSA, at every number of validators. For a quorum of 67 of 100 validators that is 56 ms in BLS against 3.7 ms. The votes are checked one by one, because a vote which does not hold must be told from the one which does (and one which names a validator burns nothing); they are not batched. **So BLS makes the QC of every block smaller at every size measured (136 bytes against 239 with 4 validators), and its check faster for every node from about 30 validators (0.036 ms for each ECDSA signature against 0.8 ms for the whole aggregate), and it makes the work of the leader larger at every size.** For a chain of 4 to 20 validators the form with signatures is cheaper in time and BLS saves bytes.

**Limits:**

- **A running chain is not switched.** The mode is read from the genesis and has no digest of its own: a chain started without `bls-keys` and a node which is given the key would not agree on the blocks. A change of `bls-keys` on a chain with blocks makes the node refuse to start (it does not rewrite its config or rewind its chain). To move a chain, start a new one. This is a limit of the design, with no height at which the certificates change (the basic HotStuff engine has one, `bls-block`, and a header digest to tell the two forms; these engines do not).
- **The validators are fixed unless the genesis has `validator-vote-block`** (see [Changing the validators by vote](validator-voting.md#jolteon-and-chained-hotstuff)): then they change by votes at checkpoints, and a chain which has blocks cannot get or lose the key. With BLS certificates a validator is added with its key and proof.
- A chain of aggregates has the cost in time which the numbers above show; `relay` works with it: a relayed vote names its signer, each validator which passes it on checks it first (and only for the rounds the gate takes, before the pairing).
- The BLS signatures are those of the basic HotStuff engine (`blscert`, the vendored `blst`); **no cryptographer has read this construction** (the domain, the proof, the groups of a TC).

## Evidence against faulty validators

A node keeps the proof when it sees a validator sign two things where an honest one signs one, on every chain of this engine (with ECDSA or BLS certificates):

```
chainedhotstuff.getEvidence()     // on the console or over RPC, newest last; [] when there is none
```

- `proposal`: the leader of a round sealed two blocks of it. The two seals are compared, not the hashes of the blocks: the same block in another encoding is not a second block, and a block whose extra data is not in its canonical form is not evidence.
- `vote`: a validator signed votes for two blocks of one round (the second of them can be a vote for a block which is not on the chain). With BLS certificates the signature is one of the BLS key of the validator, and the check names the validator which signed.
- `certificate`: two QCs of one round for two blocks; every validator in both signed twice, and the entry names them (the intersection of the two sets of signers).

Each entry has the two headers, signatures or QCs, and is checked again by `Evidence.Check` in `consensus/jevid` against the validators in effect for the blocks (a chain with [validator votes](validator-voting.md#jolteon-and-chained-hotstuff) has a window per block), so it proves the fault to someone who did not see it. A node keeps an entry only if it checks. **Nothing is done to the validator:** no penalty, no automatic removal. The others can [vote it out](validator-voting.md).

What it does not catch (limits of what a node can see, not unfinished work):

- Only what reaches this node. Proposals go to everybody, so most nodes see both blocks of a leader; votes go to the leader of the next round, so a double vote is seen by that leader only. A leader of Chained HotStuff leads two rounds in a row and its vote in the first of them goes to itself: the double vote of an equivocating leader is seen only in the second round of its pair or when it votes in a round of another leader (the live test checks the proposals).
- A second vote is compared with the first one of the validator in the round. The first vote of a validator which comes after the QC of the round exists is kept (it is checked, within a budget of 64 plus one for each validator a round; the second votes have a budget of 64 a round of their own), so the faulty validator, which is usually the last to vote, is not missed because of it. A vote which comes after the round has been dropped from the table (a round later) is not compared.
- A node compares the proposals of the round it is in and of the two before it. A second block which comes later is not compared.
- A **timeout** is not evidence: a validator which sends its timeout again with a higher QC did nothing wrong, and two timeouts of one round are allowed.
- The second block of a vote may not be stored on this node (it voted for the first): the vote is parked and the block asked for. If nobody sends it, there is no evidence of that vote.
- A validator which ran two nodes with one key, or which restored an old safety file, can produce true evidence against itself: it did sign both.
- The node holds at most 256 entries, 16 for the same validator (the first ones are kept), none of more than 256 KiB (headers can be large); the table is written to the database about once a second and read at start.
- A validator which was removed on a branch is named only if it was in the window of both blocks.

## What is not done

Fast-HotStuff and MonadBFT have certificates of other types and their own issues (#212, #221). Fast-HotStuff has the BLS certificates of this engine (`v1.17.11.44`, [Fast-HotStuff](fasthotstuff.md#bls-aggregate-certificates)); neither has the validator votes or the evidence of these two engines, and MonadBFT has no BLS certificates yet.

- **BLS aggregate certificates for a running chain.** A chain has them from its genesis (see above) or never; the basic [HotStuff](hotstuff.md) engine can switch at a block.
- **No change of the validators of a running chain by a contract, no weights, no automatic removal of a validator which is down.** The validators change only by the votes of [validator voting](validator-voting.md#jolteon-and-chained-hotstuff), from a genesis which has `validator-vote-block`; a chain without it keeps the validators of its genesis for good.
- A block holds at most 7 MiB of transactions (the miner's rule, as in go-ethereum; a proposal is one message of at most 10 MiB). A validator does not vote for a block whose time is more than ten rounds ahead of its clock.
- Not tested with a power loss during a write of the safety file. No external review.

## Tests

- **Evidence** (`evidence_test.go` of the engine, `consensus/jevid`, `evidence_fault_test.go` with `-tags faulty`): two seals of a round (the same block in two encodings, a block whose seal is not its coinbase's and a validator which does not lead the round are not evidence), the second block which comes as an answer to a request, rounds one and two back, two votes (ECDSA and BLS, a vote sent twice, a vote in the name of another validator, a vote for a block of another round), votes after the QC and their budget, the second block of a vote which is not stored, two QCs of a round and who signed both, the bounds of the store, the JSON; each rule is mutated to see a test fail. A network of four validators where one seals two blocks of its round and votes for both (`go test -tags faulty -run TestEquivocatingValidator`), and on real processes `TestChainedEquivocationEvidence` in `consensus/e2e`: the three others keep proof which names only that validator and which checks from the two headers alone, and the chain goes on.
- `consensus/chainedhotstuff`: the tests of Jolteon's core on these rules (networks of 1, 4, 5 and 7 validators, stopped validators, restarts, the timeouts, the votes, the header rules, a real blockchain), and the rules of HotStuff one at a time: the lock (a fork below it, a child of the locked block, another block of the round of the lock, the lock taken from an older certificate and kept over a restart and written with the vote), the 3-chain with gaps in the rounds, commits with one of four validators stopped.
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the leader of every round, the QC of every block, a `finalized` block, one validator down (blocks are still committed), two down (the chain stops).
- **BLS certificates** (`bls_test.go` of the engine, `consensus/jcert`, `core/types/jolteon_test.go`, `params/chained_bls_config_test.go`): networks of 1, 4, 5 and 7 validators with aggregates (a silent validator and its TCs of groups, two silent in a row, no quorum and back, a restart from the safety data, a line with `relay`); the votes at the leader (a vote which names another validator, a stranger, another round or block, a timeout signature, an ECDSA signature, none: none takes a place, a vote twice counts once); the timeouts of a quorum make a TC with a group for each round of the highest QC; a QC of the other form is refused in a proposal, in a safety file at the start, and by the check (including the empty-slice second encoding); a node whose key is not the registered one signs nothing; a genesis whose keys do not hold; the QC and the TC in `jcert` at 1, 4, 5, 7, 9, 10 and 100 validators (wrong round, block, bitmap, groups out of order or shared, too many groups); the config (a key missing, twice, a proof of another, a change on a running chain); `FuzzCertificates` (any bytes in either form: no panic, and no certificate which holds in both forms; 45 seconds, 5.6 million runs, no finding), and the benchmarks of the numbers above. Three rules were removed by hand and a test failed each time (the check of the signature of a vote, the quorum of the aggregate, the check of the safety file at the start). A fourth, the check of the round window before the check of a relayed vote, only saves a pairing (the gate refuses those votes anyway), so no test can tell it was removed. On real processes `TestChainedBLSNetwork` (`make test-e2e`, both engines: four validators with `bls-keys`, 15 blocks with an aggregate each which `jcert` checks, a transaction, `chainedhotstuff_blsKey`, one validator down with TCs of groups, two down) and the Docker spec `SFS-CHAINED-BLS` (both engines, in the regression repository).
- **The relay** (`relay_test.go`, `backend_relay_test.go`, `consensus/relay`): lines, stars and rings of 4 and 7 validators decide with the key and a line of 4 does not without it; a ring of 7 with a validator cut off goes on through the timeouts and the TC; a proposal is passed on once, only after it was checked, and only the leader's is taken from another peer; a vote goes to the leader or through the peers, once; a vote of a key which is not a validator never makes a QC; a timeout which a peer sends back as this validator's own with another QC is checked; the bounds of the gate (rounds, count, bytes, table). On real processes: `TestChainedFamilyPartialMesh` (`make test-e2e`), four validators in a line with the key.
- **The test plan of #216**, in `consensus/chainedhotstuff` unless said (the same as for [HotStuff](hotstuff.md#tests)):
  - *Golden vectors* (`golden_test.go`, `core/types/hotstuff_golden_test.go`): the bytes of every message and of the safety record, the QC, the TC, the header and its hash of fixed keys, made on `v1.17.11.24` and unchanged since.
  - *Fuzz tests* (`fuzz_test.go`): `FuzzMessages` gives the core sequences of messages of all five codes from any validator (the seeds include a leader which signs two blocks in one round); the round never goes back, a validator votes once in a round and never in a round of its last timeout. 2 minutes (430,000 runs) with no finding; removing the check "one vote per round" is found by the seed of the equivocating leader. `FuzzMessageEncoding`, and for the types `FuzzJolteonExtra`, `FuzzJolteonCertificates`, `FuzzJolteonRecover`.
  - *Benchmarks* of a QC and a TC at 4, 100 and 1000 validators: see [HotStuff](hotstuff.md#tests). A QC of 1000 validators is 44.7 KB and takes 43 ms to verify, and it is in the extra data of every block; with `bls-keys` it is 263 bytes and 1.2 ms (see "BLS aggregate certificates").
  - *Twins* (`twins_test.go`, real time: `TWINS_SEEDS`, `TWINS_SEED`) and `twins_sim_test.go` (the cores are stepped by the test, with no timers, and a partition is chosen for each step: 60 schedules in a second or two, `TWINS_SIM_SCHEDULES`). The twin proposes another block when it leads. Checked: the three honest validators commit one chain. A quorum of half of the validators is found by both (see the limit below).
  - *A long run with losses* (`longrun_test.go`): 8% of the messages lost, late by up to 60 ms (one in ten by 100 to 400 ms), one validator stopped and started again from its safety record every 2 to 6 seconds; 20 seconds by default (shorter than the window, so the window check needs a run of a minute or more); agreement every second, a commit in every 30 seconds, and the whole network at the end. `HOTSTUFF_LONG_RUN=15m` for a long one.
  - *Faulty validators* (`fault_on.go`, tag `faulty`, `HOTSTUFF_FAULT`: `silent-leader`, `withhold-votes`, `invalid-proposal`, `stale-qc` (a timeout which carries the genesis QC)): `go test -tags faulty ./src/blockchain/smilobft/consensus/chainedhotstuff/`, and on real processes `make test-e2e-faulty`.
  - *Outside the project:* an **external review** before a chain holds value cannot be done inside the project.
  - *A limit of the Twins tests:* they were checked with three rules broken by hand. A quorum of half of the validators is found (both the stepped and the real-time test: "committed different blocks"). Two rules are **not** found: the commit of a block with one certified child instead of two (3000 stepped schedules and 24 real-time seeds with no failure) and the vote without the lock check (800 stepped schedules with no failure). I did not find out why the random partitions do not reach a state in which they matter: the rules which the stepped test does not find are covered by the one-rule tests of the lock and of the 3-chain (above), which fail when the rule is removed. The Twins tests find a fault of the quorum and of the agreement between the validators, not every fault of the rules.
