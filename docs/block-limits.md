# Block size limits

**TLDR:** a message of the eth protocol is 10 MiB at most, and the gas limit alone lets a block be larger than that. The miner keeps its blocks well below it; `receiptsLimitBlock` in a genesis makes the limit on receipts a rule every node checks.

## Why

- With the default gas limit (190 million, up to 230 million), about 42 million gas of zero call data makes a block of 10 MiB, and one transaction of logs makes receipts of 12.5 MiB.
- No validator takes a proposal which does not fit a message.
- A node which snap syncs gets the receipts of a block in one message. It can not get past a block whose receipts do not fit.

## What the miner does (no rule of the chain)

- Transactions of a block: at most 8 MiB less 1,000,000 bytes (since `v1.17.11.24`).
- Receipts of the transactions of a block: at most 8 MiB less 1,000,000 bytes. A transaction whose receipt does not fit waits for the next block. One whose receipt fits no block is never mined: the node logs a warning once ("A transaction can not be mined") and does not try it again until a restart (or 16,384 such transactions later); its sender has to replace it, or its later transactions wait behind it.
- A transaction has to be executed to be measured. What is thrown away this way is bounded: about the gas of one block for each block built. Once that is used up, a block takes no more transactions whose gas limit would allow a receipt above the room left (more than about 59 million gas on an empty block): senders of many transactions which never fit, ranked first by their tip, can keep such large ones out. Ordinary transactions are not affected.

## What validators refuse

- A proposal whose block is above 9 MiB (since `v1.17.11.24`).
- With `receiptsLimitBlock`: a block from that number on whose transaction receipts are above 9 MiB together (their RLP, the public ones). It is a rule of validity: no node imports such a block, and no engine which executes a proposal votes for it. Sport votes and Raft commits without executing, so there the refusal happens at import, as for a block with a wrong state.
- The receipt of the finalization of a Tendermint chain is **not** counted: a proposer can not make it smaller, so a rule on it would stop the chain. It grows with the bonding requests of an epoch (about 160 bytes each, by the size of its log): with about 20,000 of them in one epoch and a full block of logs, or about 65,000 alone, the receipts of the last block of the epoch would not fit a message, and a new node would have to use `--syncmode full` to get past it.

## `receiptsLimitBlock`

- A key of the chain config of the genesis. It is off unless the genesis has it.
- The miner rule covers honest validators. The key also covers a faulty one, which builds its own block.
- **A new chain:** set it to 0.

```json
"config": {
  "receiptsLimitBlock": 0
}
```

- **A running chain:** upgrade every node first, then `geth init` each with the same block ahead of the head.
- **Every node needs the same value.** A block above 0 which no other fork has is part of the fork id, so a node with another value is disconnected once it is passed. 0, or the block of another fork, does not change the fork id: a node without the key stays connected and takes what the others refuse.
- **The built-in networks:** on the main network, and on any node started with a network flag (`--testnet`, `--sport`, `--classic`...), the config is the one in the binary, which replaces the stored one: `geth init` can not add the key there, it takes a release.
- A block below that number which is already too large stays. A new node gets past it with `--syncmode full`.

## Replies to peers

A reply with headers aside (bodies and receipts) takes items until about 2 MiB, and never one which would make it longer than a message. A large block is served alone.
