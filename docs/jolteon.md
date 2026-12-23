# Jolteon consensus

**TLDR:** `jolteon` is a proof of authority engine with a fixed set of validators and deterministic finality, chained: a block is proposed in every round by the leader of the round, certified by the votes of a quorum (a quorum certificate, QC) which go to the leader of the next round, and committed when the block after it, of the next round, is certified too (the 2-chain rule). It is Jolteon, of Gelashvili, Kokoris-Kogias, Sonnino, Spiegelman and Xiang ([arXiv 2106.10362](https://arxiv.org/abs/2106.10362), Section 3), the protocol of DiemBFT v4 with a faster commit. It is chosen by the `jolteon` key of the genesis config. Not built: Ditto (the asynchronous fallback), BLS aggregation, validator votes (see "What is not done").

## Switch it on

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "jolteon": {
      "validators": ["0x<address of the node key of validator 1>", "0x<validator 2>", "0x<validator 3>", "0x<validator 4>"],
      "block-period": 1, "round-timeout": 2000
    }
  },
  "extraData": "0x0000000000000000000000000000000000000000000000000000000000000000",
  "mixHash": "0x000000000000000000000000000000000000000000000000536d696c6f204a6f6c746f6e",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `validators`: the addresses of the node keys. One validator, or at least four (two and three tolerate no fault). The leader of round `r` is the validator at the place `r mod N` of the list. The quorum is `ceil(2N/3)`.
- `block-period`: the least number of seconds between two blocks (default 1).
- `round-timeout`: how long a round may take on top of the block period, in milliseconds (default 2000). Each round in a row without a QC doubles the wait, up to 60 seconds. The paper gives no value for the timer: this one is ours.
- `relay` (optional, default false): the validators pass messages on, for a network which is not a full mesh.
- The timer of a round also doubles for each time four rounds per validator pass without a commit (up to the same 60 seconds): a round which needs a little more than the timer would else time out every other time, and no rounds in a row would be certified. Before this change there was no such rule, and a node which restarted could put its `finalized` block back to an older one when a certificate of an old block reached it again.
- `mixHash` must be the Jolteon digest above. `extraData` is 32 bytes of vanity.
- Every validator starts with `--mine` and its key as the node key. **Run every validator with `--gcmode archive`** (see "Crash and restart"). The validators have to be peers of each other (static or trusted peers): the votes go to one validator, and the timeouts to all. With `"relay": true` they need only be connected through each other (see "A partial mesh of validators").
- The messages go over the capability `jolteon/1`. The safety data is the file `jolteon-safety` in the data directory: do not delete it.
- A genesis which names `jolteon` and another engine is refused by the node.

## How it works

**TLDR:** the rounds of the paper are the rounds of the chain: a block has the round it was proposed in, the QC of its parent, and the TC of the round before when its proposer entered the round by timeouts.

```
round r, leader L_r
PROPOSE   L_r -> all     block B = [qc of the parent, tc of round r-1 (if the round was entered by it), r, transactions], signed
VOTE      replica -> L_{r+1}   signature over (r, hash of B), if the rule holds
          L_{r+1} with a quorum of votes: the QC of B; it enters round r+1 and proposes with it
TIMEOUT   a replica whose round took too long stops voting in it, and tells all: (r, its highest QC)
          f+1 timeouts make a replica time out; a quorum of them make the TC of r, which takes everyone to round r+1
```

- A replica votes for the block of round `r` only if `r` is above the rounds it voted in and it did not time out in, and `r` is the round after the QC of the block, or the round after a TC whose highest QC is not above the QC of the block. This is the rule of the paper, tested one condition at a time.
- A block is committed when it and its child are certified, with the rounds one after the other. The engine calls `SetFinalized` for it, so the `finalized` tag of the RPC follows. A node which does not mine (and so does not run the engine) has no `finalized` from the engine.
- The header: the extra data is 32 bytes of vanity and the RLP of the round, the QC of the parent, the TC, and the proposer's seal (one canonical form of a signature only). The coinbase is the proposer, which is the leader of the round; the hash of the block is its id. A block is valid with the QC of its parent (a quorum of distinct validators). The block with no child has no QC of its own: it is in the proposal which follows.
- **The head of the chain is the block of the highest QC.** A proposal is executed as a side block before it is voted for, and the head moves to a block when it is certified (`SetCanonical`), so the miner builds the next block on it. If something else moves the head (the sync of the node imported a block of a peer, a block with a QC which this validator has not seen yet), the engine puts it back. A block which the head left (a certified block which the timeouts of the next rounds did not carry) stays in the database as a side block.
- `Seal` waits on every validator, and the leader of a round makes the proposal from the block its miner built. It never returns a block to the miner.
- The sync of the node does not start for a peer which is ahead by up to three blocks (`SyncSlack`): validators see a certificate a little before or after one another, and a sync would stop the engine (the miner stops it for the time of a sync).
- Votes and proposals of a round more than 32 above the one of the validator are dropped, and so is what a timeout of such a round would be counted for; the certificates in a timeout (its TC and QC) are followed from any distance, because they prove themselves. A proposal whose parent the validator does not have asks the leader for it, and a QC whose block is missing asks all validators (at most one request in half a second for a block).
- A block which comes in a message is taken only if its body is the one its header names (no uncles, no blob data, the same transactions and withdrawals): the hash of a block does not cover its body (from `v1.17.11.23`).

## Crash and restart

The safety data has the round, what was voted and timed out, the QC the validator has, and the TC it entered the round by: a validator which did not get that TC can only follow with it. A safety file written by this release is not read by an older one (the validator of the older release says so and does not take part).

The node writes the state of its chain to disk now and then, and the engine keeps the blocks which are not certified as side blocks. This is the one rule which was changed in the chain (`InsertBlockWithoutSetHead` adds to the time which makes the trie flush: without it the state of the side blocks was written only when the memory was full, and a crash brought the chain back to the genesis). With the defaults a crash can still bring the head back by up to 128 blocks, and the snapshot of the node can bring it further back. **Use `--gcmode archive`**: the state of every block is on disk and the head is where it was (tested on a real blockchain). A validator whose head is behind its safety data asks for the block of its highest QC and takes it when it comes.

A validator which has blocks and no safety file does not start: it could vote again in a round it voted in (the Raft engine has the same rule). If you accept the risk of voting twice (an old copy of the file has the same risk), create the empty file `jolteon-rejoin` next to it: it works once, the node removes it when the safety data is written again. A data directory which was removed as a whole cannot be told from a new one. The file names its chain (genesis hash) and its key: the file of another chain or key counts as no file, so copy it along when a key moves to another node.

## A partial mesh of validators

**TLDR:** by default every validator has to be a peer of every other one. With `"relay": true` in the `jolteon` section of the genesis the validators need only be connected through each other (a line, a ring, a star), as with the basic [HotStuff](hotstuff.md) engine, and it costs more messages. The key is in the genesis, so every validator of the chain has it.

- **Without the key** nothing is passed on: a vote goes to the leader of the next round, and a proposal and a timeout to every validator. A validator which is not a peer of the one a message is for never gets it.
- **With the key** a validator passes on what it has checked. The signature of the sender is in the message (a vote and a timeout are signed, a proposal is sealed by its leader, a certificate proves itself), so passing on cannot forge it, and a message counts for the validator which signed it, not for the peer which delivered it. A signature of a key which is not a validator counts for nothing, whoever delivers it.
  - A proposal and a timeout which were checked are sent on to the peers, except the one they came from and the validator which signed them. Once for each message: the same one again only after a round timeout (a validator sends its timeout again when a link was down). Only for rounds from the one before the current to eight ahead, at most 64 different messages of one kind of one validator in a round, and at most 32 MiB of them: the count and the bytes are kept for each validator and kind, so a faulty leader with many big proposals cannot stop the votes and timeouts of its round from being passed on. A message which no validator signed (a certificate, an answer) is bounded by its bytes only.
  - A vote whose leader (of the next round) is not a peer is sent to all the peers; the one which gets it sends it to the leader when it is a peer, else on to its peers.
  - A proposal of the leader which another validator delivers is taken: the seal says who made the block. A request for a block goes to all the peers, as the validator which passed the message on may not have the block.
- **The cost.** In a full mesh the key adds up to `(N-1)(N-2)` copies of every proposal, with its block, and of the timeouts: use it when the mesh is not full. Each hop adds a delay. The validators must be static or trusted peers of the ones they pass messages to (the peer dropper), and a message goes to validators only: a sentry node in between does not pass it on.
- **Do not switch it on or off on a running chain** by changing the config of a node: validators with and without the key do not agree on who may send a message (one refuses what the other passes on; in MonadBFT a node without the key answers a message of code 11 or a vote of a peer which is not the signer with an error, which drops the peer). Start the chain with it, on every validator.
- The check of the signer is why the key is in the genesis: a node without it keeps the old rules, which refuse a message whose signer is not the peer.

## What is not done

- **Ditto**, the asynchronous fallback of the paper. Jolteon has no liveness guarantee while the network is asynchronous, or when the leaders can be attacked.
- **No change of the validators.** The validators of the genesis are the network for good. No validator votes, no contract selection.
- **BLS aggregate QCs.** A QC is the list of the signatures, as large as the quorum: the header of every block holds one, and a TC when it has one.
- **A node which is not a validator** follows the chain by the normal sync and has no `finalized` from the engine. Its head is the block which the header of a child certifies: when it imports a block it makes the parent of that block its head (the QC of the parent is in the header and is checked against the validators), and keeps the block itself, which has no certificate of its own yet, as a block which is not the head (`consensus.CertifiedByChild`, from `v1.17.11.37`). So its `latest` is a block behind the newest block it has, a block which only a faulty leader signed is never its head, and the head goes forward when the chain of the validators goes on (a block with a child which holds a quorum). Its receipts and the lookups of its transactions follow its head, so they are a block behind too. A validator keeps its head with the certificates it sees.
- **Accountability.** The votes are signed and can be kept, nothing checks for a validator which signed two blocks in a round.
- A block holds at most 7 MiB of transactions (the miner's rule, as in go-ethereum; a proposal is one message of at most 10 MiB). A validator does not vote for a block whose time is more than ten rounds ahead of its clock.
- Not tested with a power loss during a write of the safety file.
- The timer is ours (the paper does not give one) and was chosen for a local network: a wide area network needs a longer `round-timeout`.

## Tests

- `consensus/jolteon`: the core on networks of 1, 4, 5 and 7 validators with real signatures (the happy path, a silent validator, two silent in a row, no quorum and the chain which goes on when it is back, a restart from the safety data), the voting rule and the commit rule one condition at a time, the timeouts (the f+1 echo, the TC), the votes (a quorum of valid ones, once each), a proposal whose parent is missing, a QC whose block is missing after a crash, the header rules, a real blockchain (the proposals as side blocks, the head put back, `finalized`, the flush of the state after a crash, archive mode).
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the leader of every round, the QC of every block, a `finalized` block, one validator down (the chain goes on), two down (the chain stops).
- **The relay** (`relay_test.go`, `backend_relay_test.go`, `consensus/relay`): the same tests as for [Chained HotStuff](chainedhotstuff.md#tests) (lines, stars and rings, a ring with a validator cut off, once and checked, the signer and not the peer, the bounds). On real processes: `TestChainedFamilyPartialMesh`.
