# QBFT consensus

**TLDR:** `qbft` is a proof of authority engine with deterministic finality: a block is final when a quorum of validators committed it, there are no forks. It is the successor of the Istanbul BFT which the `istanbul` engine runs, and it fixes what IBFT lacks: a round change which proves what was prepared, and a quorum of `ceil(2N/3)`. It is chosen by the `qbft` key of the genesis config. The validators are the ones of the genesis, and can be changed [by vote](validator-voting.md).

## Switch it on

Make the `extraData` of the genesis block from the addresses of the validators, and put the `qbft` section in the config:

```
geth qbftextradata 0x<validator 1> 0x<validator 2> 0x<validator 3> 0x<validator 4>
```

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "qbft": { "epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": 2000 }
  },
  "extraData": "<the output of geth qbftextradata>",
  "mixHash": "0x00000000000000000000000000000000000000000000536d696c6f2051424654",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `block-period`: the least number of seconds between two blocks (default 1).
- `request-timeout`: the time in milliseconds before the first round gives up (default 10000). A round above zero waits that and `2^round` seconds more, up to 60 seconds.
- `policy`: who proposes: `0` round robin, `1` sticky.
- `epoch`: the open [validator votes](validator-voting.md) are dropped every `epoch` blocks (default 30000).
- `mixHash` must be the QBFT digest above: it is what tells the node the header is a QBFT header.
- Every validator starts with `--mine` and its key as the node key. The validators find each other through static or trusted peers (`admin_addPeer`, `StaticNodes`): the peer dropper can drop a peer which is not static or trusted.
- The messages of the engine go over the capability `qbft/1`, next to `eth`. A node which is not a validator does not need it.
- A genesis which names `qbft` and another engine (`istanbul`, `sport`, ...) is refused by the node, and so is one which names no engine at all and has no `terminalTotalDifficulty`.

## How it works

**TLDR:** the three phases of IBFT, with the proof of a prepared block carried in the round change.

```
PRE-PREPARE   the proposer of the round sends the block
PREPARE       a validator which accepted it sends the hash
              with a quorum of PREPAREs the block is prepared in this round
COMMIT        a prepared validator sends the hash and its committed seal
              with a quorum of COMMITs the block is committed
ROUND-CHANGE  the round timed out: ask for round r+1, and say which block was prepared
              (round and hash of the block, signed; the block and the signed
              PREPARE messages of a quorum come with the message)
```

- The quorum is `ceil(2N/3)` for every `N`. With `2F+1` and `N = 5` two quorums of 3 can share one validator, which can be the faulty one.
- A proposal is executed before a validator prepares it: the state root, the gas used and the receipts must be the ones of its header. A block which a quorum prepared is a block which every validator can import.
- A block which is proposed for the first time has its proposer as the coinbase (the coinbase decides who proposes next, and who gets the fees). A block which is proposed again keeps the coinbase of its first proposer.
- A block which is proposed again is taken as its proposer made it: the hash says nothing about the seals, the round or the body, so a validator sends the prepared block with the seals and the round emptied, and a ROUND-CHANGE whose block has them, or another body, is refused. Releases before `v1.17.11.23` sent it on as it came, and one faulty validator could make every proposal of a height invalid.
- A message has only the parts which its code uses (a committed seal on a COMMIT, a block and a proof on a ROUND-CHANGE), so nobody can pad the message of another validator; a second ROUND-CHANGE of a sender for a round is not passed on. A proposal block above 9 MiB is refused (the miner builds none above 8 MiB): one which only just fits a message could not be sent again with the proof of a later round.
- Rounds are bounded: a round which does not fit the header (above 2^32-1) is refused, a ROUND-CHANGE or PRE-PREPARE more than 1000 rounds ahead is refused, the backlog of future messages is capped per validator, and a proof or justification has no more messages than there are validators.
- The proposer of round `r+1` needs the signed ROUND-CHANGE messages of a quorum. If any of them says a block was prepared, it must propose the block of the highest prepared round among them. Its PRE-PREPARE carries the signed ROUND-CHANGE messages of a quorum, and the PREPARE messages of the highest prepared round: one block and one proof, so it stays under the 10 MiB of a message whatever the number of validators. Every validator can check the choice. There is no lock: this proof is what keeps a prepared block from being replaced.
- A validator which receives a justified PRE-PREPARE of a round above its own goes to that round. A validator which sees `F+1` others past its round goes to the smallest of their rounds.
- The hash of a block has neither the committed seals nor the round: a block is one hash in every round which tries it. The committed seal is the signature of the hash of the header with the round of the commit, so a seal of one round is no seal of another.
- A header is valid with committed seals of at least a quorum of distinct validators of the parent. The validators of block `n` are the ones the header of block `n-1` names. The proposer of the block is the coinbase: it is a validator, and the quorum signed the header with it.
- A signed message which comes inside another one (the proof of a prepared block, the justification of a round) is checked once per height.

## Safety data: what a validator keeps on disk

**TLDR:** a validator writes what it signs before it sends it, to the file `qbft-safety` in `<datadir>/geth/`. Do not delete the file, and do not start a validator from an old copy of it.

- Written before every PRE-PREPARE, PREPARE, COMMIT and ROUND-CHANGE: the height, the highest round signed in, the highest round asked for, and the prepared block with its proof. The write is flushed and renamed over the old file. If it fails, the message is not sent.
- After a restart in the middle of a height the validator starts above the last round it signed in, and asks for that round with the block it had prepared.
- **Run validators with `--gcmode archive`.** Without it a crash can put the head of the chain back, and a validator whose safety file is above its head waits (below).
- **The file names its chain and its key** (the genesis hash and the address). The file of another chain or another key counts as no file.
- **The file is lost** (the chain has blocks and the chain database notes that this key had a file before): a validator of the head does not start, and on a chain whose validators vote also a node which is not one. If the operator accepts the risk of signing twice, create the empty file `qbft-rejoin` next to it: it works once, and does nothing to a file which is there and not ahead of the chain.
- **Moving a validator key to another node:** copy `qbft-safety` with it, from the node which is stopped. The note is per key: a node whose database notes the key and which does not have its file refuses to start as above; a node which never had a file for it starts, with nothing to remember what the key signed. Never run two nodes with one key.
- **The file is of a higher height than the chain** (the head went back: a crash without archive mode, a copy of older chain data, `debug.setHead`): the validator signs nothing until the chain is at that height again. If more than a third of the validators are in this state at once the chain stops, and `qbft-rejoin` is the way out.
- **The file cannot be read:** the validator signs nothing at that height.
- **The whole data directory is removed**, or restored from an old copy: the node cannot see that.
- **Upgrade from a release without the file** (up to `v1.17.11.22`): nothing to do, the node writes it at the first start.

## Evidence against faulty validators

**TLDR:** a node keeps the proof when it sees a validator sign two things where an honest one signs one, and shows it over RPC. Nothing is done to the validator: no penalty, no automatic removal. The others can [vote it out](validator-voting.md). It works on every QBFT chain, with no setting and no change of any message or rule.

```
qbft.getEvidence()               // the list, newest last: id, kind, height, round, validator, the two digests, size
qbft.getEvidenceById(id)         // one record, with the two signed messages
qbft.checkEvidence(record)       // null when the record proves what it says; the record is not kept
```

(On the console of `geth` these are the methods of the `qbft` object; over RPC `qbft_getEvidence`, `qbft_getEvidenceById`, `qbft_checkEvidence`. `checkEvidence` decodes up to two messages of 10 MiB and recovers two signatures for each call: like the rest of the `qbft` namespace, do not expose it.)

What an honest validator signs once in a round of a height (the safety file keeps it from signing again after a restart), and what is evidence when there are two about two blocks:

- `proposal`: two PRE-PREPARE messages of the proposer of the round. Only a proposal whose parent is the last block of this chain counts.
- `prepare`: two PREPARE messages of one validator.
- `commit`: two COMMIT messages of one validator.

Not evidence: a ROUND-CHANGE (a validator which restarts or learns more asks again), and messages of two rounds or two heights (the rules allow them).

How it works:

- The core keeps the first signed message of each (sender, kind, round) of the height, and when a second one comes about another block it gives the pair to the backend. The check is made before the handlers, which refuse the second message: it does not fit the proposal (PREPARE and COMMIT), or the round has its PRE-PREPARE (proposal). A PREPARE inside the proof of a ROUND-CHANGE counts too.
- Rounds: a vote is kept from 16 rounds below the round of the core to 8 above. A proposal holds a block (up to 10 MiB), so only the one of the round the core is in is kept, and only from the proposer of that round: one slot, which nobody else can fill. (The handler refuses a PRE-PREPARE of a lower round before it is compared, and follows a justified one of a higher round to that round first, so a proposer is found in the round it is followed to.) At most 2 records of a kind are given for a validator at one height, whatever the rounds.
- The core checks the pair before it gives it (`Evidence.Check`); if it is not evidence, the second message takes the place of the first. A first message of a proposer which is no proposal of this height (the block has another number or another parent) is not kept at all, so it cannot hide a proposer which then says two things.
- The backend, in a goroutine of its own (the core does not wait for the disk; what waits is at most 64 MiB, and a record which does not fit is dropped and logged), checks the pair again (`Evidence.Check`: both messages decode, are signed by that validator of the height, are of that kind, height and round, and are about two different blocks; a signature written the other way, which is no other message, is refused) and keeps it in the chain database. The check needs only the two messages and the validators of the height, so it proves the fault to a node which did not see it.
- Storage: each record under its own key, an index of at most 128 PREPARE and 128 COMMIT records (8 for a validator) and 8 PRE-PREPARE records (2 for a validator, 64 MiB). The index is written before the records which left it are removed; an index which cannot be read is started again and the records it named are removed. When a kind is full the oldest record of the validator with the most records of it goes, so a validator which signs a lot does not push out the evidence against the others. `getEvidence` gives the index, not the messages.

What it does not catch, and what it does not prove:

- **Only what reaches this node.** A second PREPARE or COMMIT does not fit the proposal and is not passed on by the nodes which saw it, so two messages meet only at a node which got both from the validator directly (a validator sends to all). A message of the height before, which comes after the next height started, is not compared.
- **A QBFT message names no chain.** A PREPARE or a COMMIT signed on another chain which used the same key, at the same height and round, looks the same here: such a record says that the key signed two blocks at this height and round, here or on that chain. A proposal is tied to this chain by its parent block.
- A validator which ran two nodes with one key, or started again with `qbft-rejoin` after it lost its safety file, can produce true evidence against itself. It did sign both. A node also records the evidence against itself when its own second message comes back to it.
- A vote of a round more than 16 below the round of the core or more than 8 above is not compared, and a proposal only in the round the core is in. A pair of which a record was found at a height more than twice for one validator and kind is not recorded either.
- The node can drop a record only by the rules of its store (above): validators which together sign more than their shares in a short time can push older records out.
- Nobody reviewed the checks as a cryptographer would; the messages are the ones the core always signs.

## What is not done

- **Contract selection of the validators** (the second mode of QBFT in Besu and GoQuorum) and the **transitions** list of the genesis.
- **The order of the backlog loses precision above about 16 million blocks** (a `float32` priority, inherited from IBFT). Not seen to matter.
- **The header does not check the gas limit or the base fee**, as `istanbul` does not.
- **No interoperability with Besu or GoQuorum.** The header and the messages are not theirs.
- **A penalty for a validator which signed two things.** The evidence is kept and shown; nothing slashes or removes the validator, there is no stake in the contract-less engine. The others can [vote it out](validator-voting.md).
- Speed is the one of `istanbul` and Tendermint: one block at a time, `O(N^2)` messages.

## Tests

- `consensus/qbft/core`: the rules of the core on in process networks of 1, 4, 5 and 7 validators with real signatures: the happy path, a silent proposer, a proposal which does not verify, a prepared block which is proposed again in the next round (the block of the proposer of that round is another one), the F+1 rule, the stale timer, and the justification, the proof, the committed seal, the coinbase and the bounds one by one. Each rule was removed by hand to see that a test fails, and the package was run in twelve processes at once on a loaded machine.
- `consensus/qbft/backend`: the refusal of a validator which lost its safety data, the proposal is executed, and the header rules on a real blockchain (the quorum for 1, 4, 5 and 7 validators, a seal of another round, a stranger, a validator twice, every field of the header) and a chain of blocks committed in different rounds.
- `core/types`: the header type and the hash.
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the same chain on all nodes, the seals of every block, one validator down (the chain goes on), two down (the chain stops). A proposer which is killed after it saved its proposal and before it sent it, and a validator which is killed after it saved its COMMIT with one other validator down (a `geth` built with the tag `faulty`, `QBFT_CRASH`): the height is decided in a later round, in the second case with the prepared block.
- `consensus/qbft/core` `evidence_test.go`: two PREPARE and two COMMIT messages, two proposals (also when the justification of the second is bad, when the core followed the first to its round, and when a proof of a ROUND-CHANGE carries one of the messages); none from honest messages (other round, other height, other validators, a PREPARE and a COMMIT, a non validator, a forged signature, a proposal of a validator which is not the proposer, a proposal of another chain, a round above the window, a vote written with another signature); the window and the clean up; every field of a record changed one by one (`Check` refuses it); the JSON of a record; honest networks of 4 validators with a silent proposer (no evidence anywhere) and a network where one validator signs a second PREPARE (all four record it); a fuzz test of `Check`. Each line of the detection and of the store was removed by hand to see that a test fails; some lines stay equal in effect because another line does the same (the size guard before the decoder, the early return for a repeated digest, the height check of a vote and the block number check of a proposal, which the check of the pair in `found` makes too, the second check of the height in the backend, and the lock of the read calls).
- `consensus/qbft/backend` `evidence_test.go`: a record is checked against the chain (validators of its height, the parent of a proposal, a height which is not yet known), kept once, served by id, read again after a restart, the budgets (a validator's share, a kind full, a flood, big records do not push out small ones) and what leaves the index leaves the database.
- `consensus/e2e` (`make test-e2e-faulty`): four `geth` processes, the first a build with the tag `faulty` which sends a second PRE-PREPARE, PREPARE and COMMIT in every round (`QBFT_EQUIVOCATE`): the three others keep a record of each kind, naming only the first validator, every record checks on every node over RPC, one with another name does not, and the chain goes on.
