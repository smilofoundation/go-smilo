# Fast-HotStuff consensus

**TLDR:** `fasthotstuff` is a proof of authority engine with a set of validators (fixed, or changed by votes from `v1.17.11.45` if the genesis says so) and deterministic finality, chained, with the 2-chain commit: **the Jolteon engine ([docs/jolteon.md](jolteon.md)) with the view change of Fast-HotStuff** (Jalalzai, Niu, Feng, Gai, [arXiv 2010.11454](https://arxiv.org/abs/2010.11454) v10, IEEE TDSC 2024, the pipelined form). After a failed round the next leader proves with an aggregated QC (`AggQC`: a quorum of signed NEW-VIEW messages and the highest QC among them) that its block extends the highest QC the validators hold. The two engines differ in one thing the validators can see: the first timeout of a round goes to the leader of the next round only (a linear view change when one leader fails), where Jolteon sends it to everyone. The rest (the vote rule, the commit rule, the chain, the header) is Jolteon's. It is chosen by the `fasthotstuff` key of the genesis config. With `bls-keys` in the genesis its QCs and AggQCs are BLS aggregates (see "BLS aggregate certificates"). The validators change by votes at checkpoints when the genesis has `validator-vote-block` (see "Validator votes"). Open work (#212): evidence; the engine has no blacklisting by proof (see "What is not done").

## Switch it on

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "fasthotstuff": {
      "validators": ["0x<address of the node key of validator 1>", "0x<validator 2>", "0x<validator 3>", "0x<validator 4>"],
      "block-period": 1, "round-timeout": 2000
    }
  },
  "extraData": "0x0000000000000000000000000000000000000000000000000000000000000000",
  "mixHash": "0x0000000000000000000000000000536d696c6f2046617374486f745374756666",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `validators`: the addresses of the node keys. One validator, or at least four (two and three tolerate no fault). The leader of round `r` is the validator at the place `r mod N` of the list. The quorum is `ceil(2N/3)`.
- `block-period`: the least number of seconds between two blocks (default 1).
- `round-timeout`: how long a round may take on top of the block period, in milliseconds (default 2000). Each round in a row without a QC doubles the wait, up to 60 seconds. The paper gives no value for the timer: this one is ours.
- `relay` (optional, default false): the validators pass messages on, for a network which is not a full mesh.
- `bls-keys` (optional): the BLS keys of the validators, which make every QC and AggQC an aggregate (see "BLS aggregate certificates").
- The timer of a round also doubles for each time four rounds per validator pass without a commit (up to the same 60 seconds): a round which needs a little more than the timer would else time out every other time, and no rounds in a row would be certified. Before this change there was no such rule, and a node which restarted could put its `finalized` block back to an older one when a certificate of an old block reached it again.
- `mixHash` must be the Fast-HotStuff digest above ("Smilo FastHotStuff"). `extraData` is 32 bytes of vanity.
- Every validator starts with `--mine` and its key as the node key. **Run every validator with `--gcmode archive`** (see "Crash and restart"). The validators have to be peers of each other (static or trusted peers), or with `"relay": true` connected through each other (see "A partial mesh of validators").
- The messages go over the capability `fasthotstuff/1`. The safety data is the file `fasthotstuff-safety` in the data directory: do not delete it.
- A genesis which names `fasthotstuff` and another engine is refused by the node.

## How it works

**TLDR:** the views of the paper are the rounds of the chain. A block has the round it was proposed in, the QC of its parent, and the AggQC (the TC of Jolteon) of the round before when its proposer entered the round by NEW-VIEW messages.

```
round r, leader L_r
PROPOSE    L_r -> all        block B = [qc of the parent, AggQC of round r-1 (if the round was entered by it), r, transactions], signed
VOTE       replica -> L_{r+1}   signature over (r, hash of B), if the rule holds
           L_{r+1} with a quorum of votes: the QC of B; it enters round r+1 and proposes with it
NEW-VIEW   a replica whose round took too long stops voting in it and sends (r, its highest QC), signed:
             the first time, to L_{r+1} only
             L_{r+1} with a quorum of them: the AggQC of round r; it enters round r+1 and proposes with it
           NOT in the paper, from Jolteon (the paper leaves the synchroniser open): the same message again, with the timer doubled,
             goes to ALL validators, and so does the first one of a round which was entered after a failed round (the next leader
             may be faulty too), and the one a replica sends because f+1 validators timed out (the echo)
```

- **What the AggQC is here.** A quorum of entries, each a validator's signature over (the chain, the round, the round of its highest QC), and the highest QC among them in full. A validator checks the signatures of the entries and the signatures of that one QC; it does not check any other QC (the paper's saving). The paper signs the block of the QC; this engine signs its round, so a leader cannot give a QC a lower round than it has. That is what Jolteon's timeout certificate already did: the AggQC is that object. With ECDSA there is no aggregate signature: every entry signature is checked one by one (the paper's other saving, from BLS aggregation, is not built).
- **The vote rule** (the paper's `PipelinedSafeBlock`, in the form of Jolteon): a replica votes for the block of round `r` only if `r` is above the rounds it voted in and it did not time out in, the block carries a QC of its parent that the replica holds, and `r` is the round after that QC, or the round after the AggQC which entered it and the QC is not below the highest in the AggQC. This is stricter than the text of the paper (which asks only that the block extends the highest QC of the AggQC and does not say that the parent is certified) on purpose: a review found a possible exploit of the looser text, not simulated.
- **The commit rule** (the direct chain): a block is committed when the block after it is certified and the rounds are one after the other. A certified block whose parent is of an earlier round than the one before commits nothing. This is the rule which stops the attack of the Twins paper (arXiv 2004.10617 v2, appendix F) on an earlier manuscript of Fast-HotStuff, which committed over rounds which are not adjacent: four honest validators, partitions only. The attack is a test (`TestTwinsAttackOnTheEarlyFastHotStuffManuscript`): every block of the figure passes the vote rule, and the commit rule commits only the common block; the test fails with the old commit rule. The engine calls `SetFinalized` for the committed block, so the `finalized` tag of the RPC follows. A node which does not mine has no `finalized` from the engine.
- **A validator does not move to the next round on its own** (the paper's NEXTVIEW increments the view at a timeout): it stops voting in the round (written to disk before the timeout leaves) and waits for a QC, an AggQC, or the TC of the broadcast timeouts. The promise is the same (no vote below the next round), and the rounds of the validators cannot drift apart.
- The header, the head of the chain (the block of the highest QC; proposals are executed as side blocks), `Seal`, the sync (`SyncSlack`), the requests for a missing block: as in Jolteon, see [docs/jolteon.md](jolteon.md).
- **Cost of the first timeout going to the next leader only:** when the next leader is silent, the first NEW-VIEW is lost and the broadcast comes at the second timer: one more timer than Jolteon (Jolteon: the TC at T, the next block at 3T; here the TC at 2T, the next block at 4T). The first timeout of a round entered after a failed round is broadcast, so for several faulty leaders in a row the extra does not grow (by the trace of two reviews; the plan review had computed up to `(2^k - 1)` extra timers if every first timeout went to the leader only). Measured by the code review, in-process, timer 150 ms, time to 20 blocks, 3 runs each, Jolteon against this engine: 4 validators with validator 2 silent 4.6 s against 6.1 to 6.7 s (+33 to +46 percent); 4 validators with validator 1 silent 5.2 to 6.8 s against 5.6 to 5.9 s (noise); 7 validators with 2 and 4 silent 17 to 23 s against 25 to 27 s; 7 validators with 1 and 2 silent in a row 4.7 to 7.1 s against 7.1 to 8.6 s. A 2|2 partition of 4 validators which heals resumes as fast as Jolteon (hold of 1, 2.5 and 5 s). Not measured on real processes or a wide area network. The happy path and one failed leader whose next leader is up cost the same as Jolteon, with fewer messages.
- A block which comes in a message is taken only if its body is the one its header names (no uncles, no blob data, the same transactions and withdrawals): the hash of a block does not cover its body (from `v1.17.11.23`).

## BLS aggregate certificates

**TLDR:** with `bls-keys` in the `fasthotstuff` section of the genesis, every QC is **one BLS signature of 96 bytes and a bitmap** of who signed, and every AggQC (the TC of the chain) is a short list of such groups, from block 1. Without the key nothing changes: the headers, the messages, the hashes and the safety file of a chain are byte for byte those of the release before (golden vectors of the hashes, of the QC, the AggQC, the extra data, the header, the vote, the timeout and the safety data were made on the release before and are tests: `core/types/fasthotstuff_golden_test.go`, `consensus/fasthotstuff/golden_test.go`). It is a choice made when the chain is made: **a running chain cannot be switched** (see the limits).

```
"fasthotstuff": {
  "validators": ["0x<validator 1>", "0x<validator 2>", "0x<validator 3>", "0x<validator 4>"],
  "block-period": 1, "round-timeout": 2000,
  "bls-keys": {
    "0x<validator 1>": { "key": "0x<48 bytes>", "proof": "0x<96 bytes>" },
    "0x<validator 2>": { "key": "0x<48 bytes>", "proof": "0x<96 bytes>" }
  }
}
```

**To make a chain with it:**

1. On each validator: `geth hotstuffblskey --chainid <id> <datadir>/geth/autonitykeys` prints its entry (`fasthotstuff.blsKey()` on the console gives the same, but only on a node of a chain which has `bls-keys` already).
2. Put the entries of **all** the validators into `bls-keys`: exactly one for each validator, no more, no key twice. The genesis is refused otherwise, and a node whose keys do not hold (a proof which is not of the key, the chain id, the address) does not start.
3. Every validator starts with `--mine`, as before. The key is the BLS key in `<datadir>/geth/autonitykeys`. A node whose BLS key is not the registered one signs nothing and logs `the BLS key of this node is not the one registered for its address`: it is as a validator which is down.

**What changes** (the same as in [Chained HotStuff](chainedhotstuff.md#bls-aggregate-certificates), which shares the code, `consensus/jcert`):

- **A QC** is `Agg` and `Signers` (a bitmap over the validators of the genesis, in their order) in place of the list of signatures. **An AggQC** is `Groups`: the timeouts of a quorum of validators, one group for each round of the highest QC which a validator had, in the order of those rounds; each group is one aggregate and a bitmap, and the groups do not share a validator. The QC which the AggQC holds has to be the one of the highest group (checked after the groups, as before after the entries).
- **A vote and a timeout name their signer** (an optional trailing field `Signer`): a BLS signature does not give back an address. A vote which names another validator is refused before it takes a place, and without `relay` a vote which names another validator than the peer which sent it is refused before the pairing. The zero address written as the signer (a second encoding of the message) is refused as a bad message, and **on a chain without `bls-keys` a message which names a signer at all is refused**.
- **The hashes are the engine's own.** The message of a vote and of a timeout is made from the Fast-HotStuff hashes (`fasthotstuff/vote/1`, `fasthotstuff/timeout/1`) inside a domain of this engine, the chain id and the hash of the genesis: a signature of a validator of Jolteon or of Chained HotStuff with the same key counts for nothing here (a test signs the same round and block with the hashes of Jolteon and shows both ways).
- **The seal of the proposer** stays an ECDSA signature of the leader.
- **Both forms are never accepted on one chain.** A QC with signatures on a chain of aggregates (and the reverse) is refused, as is one with both. The safety data a validator loads at its start is checked as a message would be: a file whose QC or TC is of the other form is refused, and the validator does not take part (it logs why). From this release the safety data is checked at the start on every chain; it was not before, and a file of a chain with signatures holds only valid certificates.
- The first timeout of a round still goes to the next leader only; the AggQC is made there from the timeouts which reach it.

**What it costs:** the certificates are the ones of the [Chained HotStuff](chainedhotstuff.md#bls-aggregate-certificates) measurement (`consensus/jcert` benchmarks, the hashes do not change the work): a QC is 136 bytes with 4 validators and 263 with 1000, against 239 bytes and 44.7 KB in signatures. One vote costs more in BLS (0.83 ms against 0.055 ms at the leader of the next round), the check of a QC is faster for every node from about 30 validators. For 4 to 20 validators the form with signatures is cheaper in time and BLS saves bytes.

**Limits:**

- **A running chain is not switched.** The mode is read from the genesis config, which is not in the hash of the genesis block: a node which is given a genesis with the same block and no `bls-keys` has the same genesis hash and would not agree on the blocks. A change of `bls-keys` on a chain with blocks makes the node refuse to start (it does not rewrite its config or rewind its chain). **A node of a release before this one reads a genesis with `bls-keys` and ignores them**: it keeps the form with signatures and cannot follow the chain. To move a chain, start a new one.
- The timeout names the highest QC it has, and that QC is not signed by the timeout (the same in the form with signatures): it is checked as a QC and a validator cannot be made to sign a different one, but the pair (timeout, QC) is not bound together. The AggQC keeps one QC, the highest, and the rounds of the groups.
- **A timeout costs a pairing before it is counted** (as in Jolteon): a validator peer can make a node check a replayed timeout, a timeout of a far round with a bad signature, a QC of its own with a well-formed bitmap, or a TC of up to N groups, each time. Only a peer which is a validator can send these (the sender is checked first), and a TC which fails is not remembered, so it is checked again. Votes are checked cheaply first (the window of rounds, the author, a validator which has voted, a validator of the set).
- The validators are the ones of the genesis, unless the genesis has `validator-vote-block` and `epoch` (see "Validator votes"). Evidence and a synchroniser of the paper are not built (see below).
- The BLS signatures are those of the basic HotStuff engine (`blscert`, the vendored `blst`); **no cryptographer has read this construction** (the domain, the proof, the groups of an AggQC).

## Validator votes

**TLDR:** with `validator-vote-block` and `epoch` in the `fasthotstuff` section of the genesis the validators add and drop validators by votes in the headers, at a checkpoint every `epoch` blocks, one change an epoch, counted once the checkpoint is committed (two blocks of consecutive rounds above it). Until then every certificate needs a quorum of the old list **and** of the new one. It is the rule of [Jolteon and chained HotStuff](validator-voting.md#jolteon-and-chained-hotstuff), and the page there says how to switch it on, vote and read the votes, with the RPC under `fasthotstuff_` (`propose`, `discard`, `proposals`, `getVotes`, `getValidators`, `status`).

- The QC, the AggQC (checked against the list after the block of its highest QC), the votes and the timeouts are judged by the window of lists of their block, and the leader of a round comes from the list in effect after the block it extends. The first timeout of a round goes to the leader of the next round as the sender sees it (after its highest QC); a leader which does not have the block of that QC asks for it and counts the timeout when the sender sends it again (the next timer, to every validator): a change of the list can cost one timer more than a round without it.
- **Every certificate of the engine, with signatures or BLS, is made and checked by the same code** (`consensus/jcert`, with the hashes of this engine), also on a chain without votes: before `v1.17.11.45` the form with signatures had its own check in the engine. A differential test runs the old checks and the certifier on the same QCs and TCs (a sample of cases: a short quorum, a stranger, a duplicate, a wrong round, a wrong highest QC), and they agree on all of them; it is not a proof for every input. The header is decoded once, canonically, on every chain: a header with an empty trailing item is refused, and a chain without `validator-vote-block` refuses a header with a vote field.
- Chains: a genesis with the two keys is another chain from block 0, and a chain which has blocks cannot get, lose or change them (the node does not start). A chain without them is byte for byte what it was.
- The limits of [validator voting](validator-voting.md#limits) apply: four validators need all four up to add a fifth; a node which was off for long needs a recent block it trusts; a joiner has no rail against a lost safety file.

## Crash and restart

As in [Jolteon](jolteon.md#crash-and-restart): the TC which the round was entered by is in the safety data, and the certificates in a timeout are followed from any distance.

The node writes the state of its chain to disk now and then, and the engine keeps the blocks which are not certified as side blocks. This is the one rule which was changed in the chain (`InsertBlockWithoutSetHead` adds to the time which makes the trie flush: without it the state of the side blocks was written only when the memory was full, and a crash brought the chain back to the genesis). With the defaults a crash can still bring the head back by up to 128 blocks, and the snapshot of the node can bring it further back. **Use `--gcmode archive`**: the state of every block is on disk and the head is where it was (tested on a real blockchain). A validator whose head is behind its safety data asks for the block of its highest QC and takes it when it comes.

A validator which has blocks and no safety file does not start: it could vote again in a round it voted in (the Raft engine has the same rule). If you accept the risk of voting twice (an old copy of the file has the same risk), create the empty file `fasthotstuff-rejoin` next to it: it works once, the node removes it when the safety data is written again. A data directory which was removed as a whole cannot be told from a new one. The file names its chain (genesis hash) and its key: the file of another chain or key counts as no file, so copy it along when a key moves to another node.

## A partial mesh of validators

**TLDR:** by default every validator has to be a peer of every other one. With `"relay": true` in the `fasthotstuff` section of the genesis the validators need only be connected through each other (a line, a ring, a star), as with the basic [HotStuff](hotstuff.md) engine, and it costs more messages. The key is in the genesis, so every validator of the chain has it.

- **Without the key** nothing is passed on: a vote goes to the leader of the next round, the first timeout of a round to the next leader only, the next ones to every validator, and a proposal to every validator. A validator which is not a peer of the one a message is for never gets it.
- **With the key** a validator passes on what it has checked. The signature of the sender is in the message (a vote and a timeout are signed, a proposal is sealed by its leader, a certificate proves itself), so passing on cannot forge it, and a message counts for the validator which signed it, not for the peer which delivered it. A signature of a key which is not a validator counts for nothing, whoever delivers it.
  - A proposal and a timeout which were checked are sent on to the peers, except the one they came from and the validator which signed them. Once for each message: the same one again only after a round timeout (a validator sends its timeout again when a link was down). Only for rounds from the one before the current to eight ahead, at most 64 different messages of one kind of one validator in a round, and at most 32 MiB of them: the count and the bytes are kept for each validator and kind, so a faulty leader with many big proposals cannot stop the votes and timeouts of its round from being passed on. A message which no validator signed (a certificate, an answer) is bounded by its bytes only.
  - A vote whose leader (of the next round) is not a peer is sent to all the peers; the one which gets it sends it to the leader when it is a peer, else on to its peers.
  - A proposal of the leader which another validator delivers is taken: the seal says who made the block. A request for a block goes to all the peers, as the validator which passed the message on may not have the block.
  - The first timeout of a round goes to the next leader only; with the key every validator which gets it passes it on to its peers, so that the saving of that rule is gone.
- **The cost.** In a full mesh the key adds up to `(N-1)(N-2)` copies of every proposal, with its block, and of the timeouts: use it when the mesh is not full. Each hop adds a delay. The validators must be static or trusted peers of the ones they pass messages to (the peer dropper), and a message goes to validators only: a sentry node in between does not pass it on.
- **Do not switch it on or off on a running chain** by changing the config of a node: validators with and without the key do not agree on who may send a message (one refuses what the other passes on; in MonadBFT a node without the key answers a message of code 11 or a vote of a peer which is not the signer with an error, which drops the peer). Start the chain with it, on every validator.
- The check of the signer is why the key is in the genesis: a node without it keeps the old rules, which refuse a message whose signer is not the peer.

## What is not done

- **BLS aggregate signatures for a running chain.** A chain has them from its genesis (`bls-keys`) or not at all; there is no height at which the form changes.
- **Blacklisting a leader by the proof of its bad proposal** (an idea of the paper): nothing checks for a leader which proposed against the rule, and no contract takes the proof.
- **The paper's synchroniser:** the paper has none (its liveness lemma assumes the validators are in one view). This engine uses the one of Jolteon from the second timeout on; it is not the paper's, and the paper's liveness lemmas do not cover it.
- **No change of the validators of a running chain by a contract, no weights, no automatic removal of a validator which is down.** The validators change only by the votes of [validator voting](validator-voting.md#jolteon-and-chained-hotstuff), from a genesis which has `validator-vote-block`; a chain without it keeps the validators of its genesis for good.
- **A node which is not a validator** follows the chain by the normal sync and has no `finalized` from the engine. Its head is the block which the header of a child certifies: when it imports a block it makes the parent of that block its head (the QC of the parent is in the header and is checked against the validators), and keeps the block itself, which has no certificate of its own yet, as a block which is not the head (`consensus.CertifiedByChild`, from `v1.17.11.37`). So its `latest` is a block behind the newest block it has, a block which only a faulty leader signed is never its head, and the head goes forward when the chain of the validators goes on (a block with a child which holds a quorum). Its receipts and the lookups of its transactions follow its head, so they are a block behind too. A validator keeps its head with the certificates it sees.
- **Accountability.** Nothing checks for a validator which signed two blocks in a round.
- A block holds at most 7 MiB of transactions (the miner's rule, as in go-ethereum; a proposal is one message of at most 10 MiB). A validator does not vote for a block whose time is more than ten rounds ahead of its clock.
- Not tested with a power loss during a write of the safety file, or on a wide area network (the timer is ours and was chosen for a local network).
- The AggQC of the paper was never proved by its authors to be safe against every partition: the published version adds Lemma 6 and says it was checked with the Twins simulator; no independent review was found. The tests here are the ones of the engine itself, not a proof.

## Tests

- **The relay** (`relay_test.go`, `backend_relay_test.go`, `consensus/relay`): the same tests as for [Chained HotStuff](chainedhotstuff.md#tests), with the first timeout which goes to the next leader only (a ring with a validator cut off). On real processes: `TestChainedFamilyPartialMesh`.
- `consensus/fasthotstuff`: the core on networks of 1, 4, 5 and 7 validators with real signatures (the happy path, a silent validator, two silent in a row, no quorum and the chain which goes on when it is back, a restart from the safety data), the vote rule and the commit rule one condition at a time, **the first timeout (to the next leader only, to all after a failed round, to all as a resend and as an echo, kept by the next leader itself)**, the AggQC from NEW-VIEW messages at the leader, a proposal whose TC is not the one of the round before (a stale AggQC), a proposal whose QC is not the parent's, the Twins attack as a scene (two validators with the two views of the figure), the headers, a real blockchain, restarts. Mutation tested: each rule was removed by hand and a test failed (`/tmp/fh-mut.py` in the notes of the round; two checks are covered by another one and survive removal alone: the guard of `qc_high` before a vote, and the parent hash of the QC).
- **BLS certificates** (`bls_test.go` of the engine, `consensus/jcert`, `core/types/fasthotstuff_bls_test.go`): networks of 1, 4, 5 and 7 validators with aggregates (the happy path, a silent validator whose rounds go by an AggQC of groups, two silent in a row, no quorum and the chain which goes on, a restart, the relay on a line), the votes at the leader (a vote which names another validator, a stranger, another round or block, a timeout, an ECDSA signature, a vote of Jolteon, one twice), the timeouts which make an AggQC with a group for each round, the rules of the AggQC (a QC of the TC below its groups, below a quorum, groups out of order, both forms in one certificate, each form on the other chain), a proposal of the wrong form, a key which is not the registered one, keys which do not hold, the zero signer, a signer on a chain with signatures, a safety file of the other form (both ways), the relay of a vote of the window. The golden vectors of the chain without the keys. A fuzz test of the conversion to the certificate type of `jcert` (a byte string which decodes converts and encodes to the same bytes). Mutation tested by hand: the check of the canonical signer, of the form of the message, of the safety data, of the hashes and of the author each removed, and a test fails. **The order of the cheap checks before the pairing of a relayed vote is not covered by a test** (the gate of the relay refuses the same votes: removing the check makes no test fail, it only costs a pairing). On real processes: `TestFastHotStuffBLSNetwork`.
- **Validator votes** (`votes_header_test.go`, `windows_test.go`, `votes_timeout_test.go`, `consensus/jvals`, `consensus/jcert`, `core/types/fasthotstuff_votes_test.go`): the tests of [Jolteon](jolteon.md#tests) for the windows and the votes ported to this engine's certificates (a QC which needs every list, a TC checked against the window of its block, a certificate of an unknown block, round jumps, junk which does not fill the tables, parked votes, a forged QC through a wanted block, the header rules, a batch with a bad checkpoint, a real chain which adds a validator, with signatures and with BLS keys), the first timeout to the leader after the block of the highest QC (in the old and the new list), a timeout counted by the window of its QC, the TC which falls back to a lower QC when the window of the highest does not hold, a safety file with a QC or a TC of an unknown block, a window of the genesis list against the certifier of the genesis (with signatures and with BLS, and a certificate of Jolteon's hash refused), a differential test of the old form with signatures against `consensus/jcert`, a fuzz test of the extra data, the golden vectors unchanged. Mutation checks by hand: the window of a timeout, the leader of the first timeout, the TC fallback, the safety file rule. On real processes `TestChainedValidatorVotes/fasthotstuff` and `/fasthotstuff-bls` (a fifth validator is voted in, the chain needs it with one stopped, it is voted out), and the Docker spec `SFS-CHAINED-VOTES` for `fasthotstuff`. **Not tested:** a Twins run with a change of the window, and a power loss around a checkpoint.
- `core/types`: the QC and the AggQC (a stranger, a duplicate, a short one, a wrong round, a wrong chain, a wrong highest QC), the seal.
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the leader of every round, the QC of every block, a `finalized` block, one validator down (the chain goes on), two down (the chain stops).
