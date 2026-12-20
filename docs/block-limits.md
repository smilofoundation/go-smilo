# Block size limits

**TLDR:** a message of the eth protocol is 10 MiB at most, and the gas limit alone lets a block be larger than that. The miner keeps its blocks well below it; `receiptsLimitBlock` in a genesis makes the limit on receipts a rule every node checks; receipts which are too large for a message all the same are fetched in parts.

## Why

- With the default gas limit (190 million, up to 230 million), about 42 million gas of zero call data makes a block of 10 MiB, and one transaction of logs makes receipts of 12.5 MiB.
- No validator takes a proposal which does not fit a message.
- A node which snap syncs gets the receipts of a block in one message of eth. A node of before `v1.17.11.25`, or a go-ethereum node, can not get past a block whose receipts do not fit.

## What the miner does (no rule of the chain)

- Transactions of a block: at most 8 MiB less 1,000,000 bytes (since `v1.17.11.24`).
- Receipts of the transactions of a block: at most 8 MiB less 1,000,000 bytes. A transaction whose receipt does not fit waits for the next block. One whose receipt fits no block is never mined: the node logs a warning once ("A transaction can not be mined") and does not try it again until a restart (or 16,384 such transactions later); its sender has to replace it, or its later transactions wait behind it.
- A transaction has to be executed to be measured. What is thrown away this way is bounded: about the gas of one block for each block built. Once that is used up, a block takes no more transactions whose gas limit would allow a receipt above the room left (more than about 59 million gas on an empty block): senders of many transactions which never fit, ranked first by their tip, can keep such large ones out. Ordinary transactions are not affected.

## What validators refuse

- A proposal whose block is above 9 MiB (since `v1.17.11.24`).
- With `receiptsLimitBlock`: a block from that number on whose transaction receipts are above 9 MiB together (their RLP, the public ones). It is a rule of validity: no node imports such a block, and no engine which executes a proposal votes for it. Sport votes and Raft commits without executing, so there the refusal happens at import, as for a block with a wrong state.
- The receipt of the finalization of a Tendermint chain is **not** counted: a proposer can not make it smaller, so a rule on it would stop the chain. It grows with the bonding requests of an epoch (about 160 bytes each, by the size of its log), so the receipts of the last block of an epoch can be too large for a message: they are fetched in parts.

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
- A block below that number which is already too large stays. A new node fetches its receipts in parts.

## Replies to peers

A reply of bodies or receipts takes items until about 2 MiB, and after the first never one which would make it longer than a message. A large item is served alone, and receipts which fit no message are left out, also as the first item.

## Receipts in parts (`rcpt`)

Since `v1.17.11.25` a node runs the capability `rcpt` next to `eth`. When a reply of `eth` has no receipts, the node which asked fetches those of the first block over `rcpt`, 4 MiB at a time, and checks them against the receipt root of the header like any others.

- **Nothing to set up**, and the messages of `eth` are unchanged: go-ethereum nodes and earlier releases connect as before and ignore `rcpt`.
- **Both sides need it.** A node which syncs past such a block needs a peer of `v1.17.11.25` or later which has the block.
- **The sync waits** for receipts which come in parts: the timeout of a reply does not apply to them, their own limits do.
- **Limits:** the receipts of one block up to 64 MiB (about 400,000 bonding requests), two blocks fetched at once, 30 seconds for a part and 2 minutes for a block. A peer which misses one of these times, or whose parts do not add up, is dropped. A link which can not carry the block in 2 minutes (under about 5 Mbit/s for the largest) can not sync past it.
- **Only for peers of the chain:** a connection has to run `eth` next to `rcpt`, and a node serves parts only to a peer which passed the handshake of `eth`.

## Number, gas limit, base fee and coinbase of a header

Since `v1.17.11.29` every BFT engine checks these fields, when it verifies a header and when it votes on a proposal. Before, only Tendermint and ZBFT with London bounded the gas limit and looked at the base fee: under the other engines a proposer could set any gas limit, and a London block without a base fee panicked the node which executed it. **All validators have to upgrade together.**

- **Number:** fits in 64 bits, and only the genesis is block 0. Raft and clique take the same rule, and core asks it of every block and header it inserts. The network decoding already refused a number over 64 bits, so only number 0 came from a peer. Before, every engine but Tendermint and ZBFT took any header of number 0 for the genesis and checked no seal. Under Sport, where it was tried, **one unsigned block from a peer became the head** of a chain up to 7 blocks high, or of a node which had not synced yet (#301). **A node which may have been hit** shows it in `eth_getBlockByNumber("0x0")`: a hash which is not the one of the genesis. Remove its chain data and sync again; the fix does not repair it.

- **Gas limit:** differs from the one of the parent by less than 1/1024 of it (on the first London block: of twice the parent's). Not under 5000, and not under the minimum of the chain (180 million on a chain with SmiloPay) once the parent is there. At most 2^63-1.
- **Gas used:** at most the gas limit.
- **Base fee:** none before London. From London on exactly the one computed from the parent, as go-ethereum does.
- **The miner** builds no block which these rules refuse: the gas limit moves by one step a block whatever `--miner.gaslimit` and `--miner.gastarget` say. A chain which starts below the minimum (a low gas limit in the genesis) climbs to it step by step as long as `--miner.gastarget` or `--miner.gaslimit` of the proposers is above it (the default of both is). Before, a London Tendermint or ZBFT chain which started below the minimum refused its own blocks. A genesis with a gas limit below 1024 gets no block 1.

The coinbase gets the block reward, where the engine pays one:

- **Tendermint, ZBFT without terms, Jolteon, chained HotStuff, Fast-HotStuff, MonadBFT, Raft:** the signer of the block. ZBFT with terms: the staker of the signer. **ZBFT stage B: not checked.** The whole fee goes to the pool of the term there (`reward-share-bps` is 10000), so the address gets nothing; a proposer only chooses what the `COINBASE` opcode returns.
- **QBFT, HotStuff:** a validator; the validators refuse a proposal whose coinbase is not the proposer.
- **Istanbul, SportDAO:** the signer (new in `v1.17.11.29`).
- **Sport:** not the zero address, for which nothing would be minted, also not the part of the community (new in `v1.17.11.29`). It is not bound to the signer: a vote writes its candidate there, and a vote to drop one looks like no vote.

The fees of the transactions go to the signer under Sport, SportDAO and Istanbul whatever the coinbase is.

**A chain which is running:** a new node refuses an earlier block which breaks one of these rules, so it can not sync past it. A node with the default `--miner.gaslimit` and `--miner.gastarget` built none. One with a value below 180 million may have.

The rules are tested for each engine by `TestVerifyHeaderGasAndBaseFee` in its package (the cases are in `consensus/misc/eip1559/headertest`), with a test of its proposal path, and on real nodes by `TestChainsWhichStartBelowTheMinimumGasLimit`.
