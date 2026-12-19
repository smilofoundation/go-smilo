# Block size limits

**TLDR:** a message of the eth protocol is 10 MiB at most, and the gas limit alone lets a block be larger than that. The miner keeps its blocks well below it; `receiptsLimitBlock` in a genesis makes the limit on receipts a rule every node checks.

## Why

- With the default gas limit (190 million, up to 230 million), about 42 million gas of zero call data makes a block of 10 MiB, and one transaction of logs makes receipts of 12.5 MiB.
- No validator takes a proposal which does not fit a message.
- A node which snap syncs gets the receipts of a block in one message. It can not get past a block whose receipts do not fit.

## What the miner does (no rule of the chain)

- Transactions of a block: at most 8 MiB less 1,000,000 bytes (since `v1.17.11.24`).
- Receipts of a block: at most 8 MiB less 1,000,000 bytes. A transaction whose receipt does not fit waits for the next block. One whose receipt fits no block is never mined: the node logs a warning once ("A transaction can not be mined"); its sender has to replace it, or its later transactions wait behind it.
- A transaction which may not fit has to be executed to be measured. What is thrown away this way is bounded: about the gas of one block for each block built.

## What validators refuse

- A proposal whose block is above 9 MiB (since `v1.17.11.24`).
- With `receiptsLimitBlock`: a block from that number on whose receipts are above 9 MiB (their RLP). It is a rule of validity: no engine votes for such a block and no node imports it. Sport votes without executing, so there the refusal happens at import, as for a block with a wrong state.

## `receiptsLimitBlock`

- A key of the chain config of the genesis. It is off unless the genesis has it.
- The miner rule covers honest validators. The key also covers a faulty one, which builds its own block.
- **A new chain:** set it to 0.

```json
"config": {
  "receiptsLimitBlock": 0
}
```

- **A running chain:** upgrade every node first, then `geth init` each with the same block ahead of the head. It is part of the fork id: a node with another value is disconnected once the block is passed.
- A block below that number which is already too large stays. A new node gets past it with `--syncmode full`.

## Replies to peers

A reply with headers aside (bodies and receipts) takes items until about 2 MiB, and never one which would make it longer than a message. A large block is served alone.
