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

## What is not done

- **Contract selection of the validators** (the second mode of QBFT in Besu and GoQuorum) and the **transitions** list of the genesis.
- **The order of the backlog loses precision above about 16 million blocks** (a `float32` priority, inherited from IBFT). Not seen to matter.
- **The header does not check the gas limit or the base fee**, as `istanbul` does not.
- **No interoperability with Besu or GoQuorum.** The header and the messages are not theirs.
- **Accountability.** The messages are signed and kept in the justifications, so evidence can be built, but nothing does.
- Speed is the one of `istanbul` and Tendermint: one block at a time, `O(N^2)` messages.

## Tests

- `consensus/qbft/core`: the rules of the core on in process networks of 1, 4, 5 and 7 validators with real signatures: the happy path, a silent proposer, a proposal which does not verify, a prepared block which is proposed again in the next round (the block of the proposer of that round is another one), the F+1 rule, the stale timer, and the justification, the proof, the committed seal, the coinbase and the bounds one by one. Each rule was removed by hand to see that a test fails, and the package was run in twelve processes at once on a loaded machine.
- `consensus/qbft/backend`: the refusal of a validator which lost its safety data, the proposal is executed, and the header rules on a real blockchain (the quorum for 1, 4, 5 and 7 validators, a seal of another round, a stranger, a validator twice, every field of the header) and a chain of blocks committed in different rounds.
- `core/types`: the header type and the hash.
- `consensus/e2e` (`make test-e2e`): four `geth` processes with a private transaction manager: blocks, public and private transactions, the same chain on all nodes, the seals of every block, one validator down (the chain goes on), two down (the chain stops). A proposer which is killed after it saved its proposal and before it sent it, and a validator which is killed after it saved its COMMIT with one other validator down (a `geth` built with the tag `faulty`, `QBFT_CRASH`): the height is decided in a later round, in the second case with the prepared block.
