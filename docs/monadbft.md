# MonadBFT consensus

**TLDR:** `monadbft` is a proof of authority engine with a fixed set of validators and deterministic finality, chained like [Jolteon](jolteon.md) (a block in every view, votes to the next leaders, 2-chain commit), with what MonadBFT adds: a block which a view failed to certify but which f+1 correct validators voted for is **proposed again** by the next leader, so it cannot be dropped by a leader which only wants the slot (tail-forking resistance); a **no-endorsement certificate** (NEC) lets a leader build on without a block which too few validators voted for; and a block is **speculatively committed** when it is certified in its own view. It is MonadBFT of Jalalzai, Babel, Komatovic, Klenze, Das, Elsheimy, Setrin, Bergschneider and Gilkalaye ([arXiv 2502.20692](https://arxiv.org/abs/2502.20692)). It is chosen by the `monadbft` key of the genesis config.

## Switch it on

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "monadbft": {
      "validators": ["0x<address of the node key 1>", "0x<2>", "0x<3>", "0x<4>"],
      "block-period": 1, "round-timeout": 2000
    }
  },
  "extraData": "0x0000000000000000000000000000000000000000000000000000000000000000",
  "mixHash": "0x0000000000000000000000000000000000000000000000000000536d696c6f204d6f6e6164",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `validators`: the addresses of the node keys, at least four (two consecutive views have different leaders). The leader of view `v` is the validator `v mod N`. The quorum is `ceil(2N/3)`.
- `relay` (optional, default false): the validators pass messages on, for a network which is not a full mesh.
- `block-period` (seconds, default 1) and `round-timeout` (milliseconds on top of the period, default 2000; each view in a row without a QC doubles the wait, up to 60 seconds). The paper gives no timer value: this one is ours.
- The timer of a view also doubles for each time four views per validator pass without a commit (up to the same 60 seconds): a view which needs a little more than the timer would else time out every other time, and no views in a row would be certified. Releases before this one did not have the rule.
- Every validator starts with `--mine`, its key as the node key, and **`--gcmode archive`**. The validators are static or trusted peers of each other, or with `"relay": true` connected through each other (see "A partial mesh of validators"). The messages go over the capability `monadbft/1`. The safety data is the file `monadbft-safety` in the data directory.
- A validator with blocks and no safety file does not start (create `monadbft-rejoin` next to it to accept the risk of voting twice: it works once, the node removes it when the safety data is written again). A data directory which was removed as a whole cannot be told from a new one. The file names its chain (genesis hash) and its key: the file of another chain or key counts as no file, so copy it along when a key moves to another node.

## How it works

```
view v, leader L_v
PROPOSE   L_v -> all     [block, view, tc or nec when the view follows a failed one]; the block holds the QC of its parent
VOTE      validator -> L_v and L_{v+1}    (a vote for the block in the view); L_{v+1} makes the QC of 2f+1 votes
TIMEOUT   a validator whose view took too long stops voting in it and tells all: its tip (the latest fresh proposal it voted for,
          with a vote for it) or its highest QC, and the certificate which took it to the view
TC        2f+1 timeouts: the highest tip, or the highest QC, of them; it takes everyone to the next view
```

- **Tail-forking resistance.** After a TC with a high tip the leader of the next view must propose that block again (it asks for it if it does not have it). A block which f+1 correct validators voted for is in the tip of at least one of any 2f+1 timeouts, so it is the high tip or is below a higher one which extends it: it is not abandoned.
- **The NEC.** If the leader cannot get the block (it is asked from f+1 validators at a time, again at intervals), it asks for no-endorsements: a validator which did not vote for the block signs one. With 2f+1 of them the leader proposes a fresh block on the QC of the tip. A validator which signed an NE can no longer vote for that view's proposal.
- **Commit.** A QC in the view of a fresh proposal commits its block speculatively (`SetSafe`: the `safe` tag), and with the QC of its parent in the view before, it commits the parent (`SetFinalized`: the `finalized` tag). A QC of a proposal again commits nothing.
- **A node which is not a validator** follows the chain by the normal sync and has no `safe` or `finalized` from the engine. Its head is the block which the header of a child certifies: when it imports a block it makes the parent of that block its head (the QC of the parent is in the header and is checked against the validators), and keeps the block itself, which has no certificate of its own yet, as a block which is not the head (`consensus.CertifiedByChild`, from `v1.17.11.37`). So its `latest` is a block behind the newest block it has, a block which only a faulty leader signed is never its head, and the head goes forward when the chain of the validators goes on (a block with a child which holds a quorum). Its receipts and the lookups of its transactions follow its head, so they are a block behind too. A validator keeps its head with the certificates it sees.
- **The head of the chain is the block of the highest QC**, as in Jolteon (side blocks, the engine owns the head, `SyncSlack`). A block which is proposed again is the same block: one hash.
- **The header** has the view the block was made in, the QC of the parent and the seal of the leader of that view; the proposal (with its TC and NEC) is a message, not part of the block. A block is valid with the QC of its parent, which may be of a later view than the one the parent was made in (a proposal again).
- **Safety data** (a file written before a vote, a timeout, an NE or a proposal leaves): the view, the highest voted view, the high QC, the local tip, the last TC, the proposal ids voted for in the last 128 views, the views in which an NE was sent, the view proposed in.
- The certificates in a timeout, and a TC on its own, are followed from any distance: they prove themselves. Only what is counted for a certificate of the validator's own is bounded to 32 views above it.
- A validator does not vote for a block whose time is far ahead of its clock (ten views, or 30 seconds), as Jolteon does.
- A block which comes in a message is taken only if its body is the one its header names (no uncles, no blob data, the same transactions and withdrawals): the hash of a block does not cover its body (from `v1.17.11.23`).

## A partial mesh of validators

**TLDR:** by default every validator has to be a peer of every other one. With `"relay": true` in the `monadbft` section of the genesis the validators need only be connected through each other (a line, a ring, a star), as with the basic [HotStuff](hotstuff.md) engine, and it costs more messages. The key is in the genesis, so every validator of the chain has it.

- **Without the key** nothing is passed on: a vote goes to the leader of its view and the one of the next, a proposal and a timeout to every validator, and the requests of the recovery to the validators asked. A validator which is not a peer of the one a message is for never gets it.
- **With the key** a validator passes on what it has checked. The signature of the sender is in the message (a vote and a timeout are signed, a proposal is sealed by its leader, a certificate proves itself), so passing on cannot forge it, and a message counts for the validator which signed it, not for the peer which delivered it. A signature of a key which is not a validator counts for nothing, whoever delivers it.
  - A proposal and a timeout which were checked are sent on to the peers, except the one they came from and the validator which signed them. Once for each message: the same one again only after a round timeout (a validator sends its timeout again when a link was down). Only for rounds from the one before the current to eight ahead, at most 64 different messages of one kind of one validator in a round, and at most 32 MiB of them: the count and the bytes are kept for each validator and kind, so a faulty leader with many big proposals cannot stop the votes and timeouts of its round from being passed on. A message which no validator signed (a certificate, an answer) is bounded by its bytes only.
  - A vote whose leader (of the next round) is not a peer is sent to all the peers; the one which gets it sends it to the leader when it is a peer, else on to its peers.
  - A proposal of the leader which another validator delivers is taken: the seal says who made the block. A request for a block goes to all the peers, as the validator which passed the message on may not have the block.
  - A TC (which no validator signs) is passed on once for each different one, and again only after a round timeout. Only the vote at the leader of the next view counts: with the key it goes there through the peers, and to the leader of its own view too when that one is a peer, as without the key.
  - **The requests of the recovery** (a proposal again after a TC with a high tip, when the leader of the next view lacks the block) carry no signature, so with the key the leader signs them, with the TC in what it signs, so that a validator which passes the request on cannot put another TC in its place (the message code 11, `msgSignedRequest`, which a node without the key refuses): a validator which passes one on or answers it knows who asked, and only the leader of the view after the TC is believed. A request goes to one validator or to all; the answer (the no-endorsement, signed, or the block) goes to the leader, or to the peers when the leader is not one. The block is passed on only by a validator which passed on the request for it, because a block has no signature to check.
- **The cost.** In a full mesh the key adds up to `(N-1)(N-2)` copies of every proposal, with its block, and of the timeouts: use it when the mesh is not full. Each hop adds a delay. The validators must be static or trusted peers of the ones they pass messages to (the peer dropper), and a message goes to validators only: a sentry node in between does not pass it on.
- **Do not switch it on or off on a running chain** by changing the config of a node: validators with and without the key do not agree on who may send a message (one refuses what the other passes on; in MonadBFT a node without the key answers a message of code 11 or a vote of a peer which is not the signer with an error, which drops the peer). Start the chain with it, on every validator.
- The check of the signer is why the key is in the genesis: a node without it keeps the old rules, which refuse a message whose signer is not the peer.

## What is read, what is not built

- Read from the paper: the whole protocol (the pseudocode of Algorithms 1 to 7), Lemma 4, Lemma 5 and Theorem 1 (safety). Not read: the liveness theorems and the text of the worked examples (figures 13 and 14); the paper is v4 of July 2026.
- **Not built: backup QCs** (leader fault isolation: the old leader makes a QC from the votes sent to it and broadcasts it) and **the QC made of the tip votes** which timeouts carry. They are for latency: without them a view with a slow leader costs a timeout (this is the paper's own description of the happy path without them), and a Byzantine leader costs one view. A validator still accepts such a QC, in a header or a proposal. Do not claim fault isolation.
- Not built, as in Jolteon: BLS aggregate certificates (a QC is the list of the signatures), changing the validators, accountability. Tips are not nested (a tip with an NEC has no TC, a tip with a TC has a TC with a high QC), as the paper allows.
- A block holds at most 7 MiB of transactions (the miner's rule, as in go-ethereum; a proposal is one message of at most 10 MiB).
- Not tested: a power loss during a write of the safety file, clocks which differ by more than the drift check, a wide area network.

## Tests

- **The relay** (`relay_test.go`, `backend_relay_test.go`, `consensus/relay`): lines, stars and rings of 4 and 7 validators decide with the key and a line of 4 does not without it; a ring of 7 where a proposal is lost for everybody but its leader and two validators are silent in the view, so that the leader of the next view asks for the block and the no-endorsements through the peers (36 signed requests and 39 answers in the run); the signed requests (a request signed by a validator which is not the leader is refused, one for another validator is passed on and not answered, the answer goes through the peers); the votes and timeouts of a signer which is not a validator count for nothing. On real processes: `TestChainedFamilyPartialMesh`.
- `consensus/monadbft`: networks of 4, 5 and 7 validators (happy path, a silent validator, two in a row, no quorum and back, a restart); the rules of the core one at a time on a scene which the test plays (votes to two leaders, the tip and the timeout message, a proposal again voted with the high tip of the TC as the new tip, the leader which proposes the high tip again, a missing high tip which gives an NEC, an unexecutable block counted as missing, the NE rules and their persistence, the commit and speculative commit); the header rules; the proposal checks (the core alone).
- `core/types`: the QC, the NEC, the fresh tip (every line of ValidFreshTip), the TC (every line of ValidTC), the seal.
- `consensus/e2e`: four `geth` processes: blocks by the leader of the view with the QC of the parent, public and private transactions, `safe` and `finalized` blocks, one validator down (goes on), two down (stops).
