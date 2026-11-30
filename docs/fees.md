# Fees and SmiloPay

**TLDR:** every transaction on every chain needs SmiloPay. Whether it also costs coin depends on the chain's genesis block. `core/fee_rules_test.go` pins these rules.

## SmiloPay

- Each account has SmiloPay, which grows back over blocks. How much and how fast depends on its coin balance.
- A transaction needs SmiloPay and coin for its whole gas limit up front, at its gas price.
- What is not used comes back, for both.
- It costs gas times price, so a transaction with gas price 0 costs no SmiloPay at all.

## What a transaction costs

Gas used, times gas price. SmiloPay always pays it. Coin depends on the chain:

- **Sport, gas refunded** (`isGasRefunded`): no coin. Gas is free.
- **Sport, gas refunded, failing transaction:** coin, to the block producer.
- **Sport, gas not refunded:** coin, to the block producer.
- **Tendermint, SportDAO or Istanbul with an Autonity contract:** coin, to the contract, which shares it among the stake holders. `isGasRefunded` is ignored.

## The lowest gas price

- With an Autonity contract, a block can't carry a transaction below the contract's minimum gas price.
- Sport has no such rule: only each node's transaction pool has a floor. A block producer can include transactions at price 0.
- Private transactions must have gas price 0, so SmiloPay does not limit them. An Autonity chain which takes them needs a minimum gas price of 0.

## Changes

- Before `v1.9.7.4` a Sport chain with refunds destroyed the coin deposit of unused gas, no chain gave back SmiloPay for unused gas, and a block could carry a private transaction with a gas price, which splits the chain.
- Blocks made before these changes don't replay to the same state.

## Decided, not built yet

- **Staked coin should earn SmiloPay.** Today only the account's coin balance counts. Stake is held in the Autonity contract, so it earns nothing. To be designed with the port of Autonity 0.10.1, which changes how staking and coins work.
