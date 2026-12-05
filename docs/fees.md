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

- With an Autonity contract, a block can't carry a transaction below the contract's minimum gas price. For Tendermint with the contract of 0.10.1 that is its minimum base fee (`getMinimumBaseFee`, `minBaseFee` of the genesis): go-smilo has no base fee (London is off), the number is a floor on the gas price.
- Sport has no such rule: only each node's transaction pool has a floor. A block producer can include transactions at price 0.
- Private transactions must have gas price 0, so SmiloPay does not limit them. An Autonity chain which takes them needs a minimum gas price of 0.

## Changes

- Before `v1.9.7.4` a Sport chain with refunds destroyed the coin deposit of unused gas, no chain gave back SmiloPay for unused gas, and a block could carry a private transaction with a gas price, which splits the chain.
- Blocks made before these changes don't replay to the same state.

## Staking with the contract of 0.10.1

- Stake is not coin. `bond` takes an amount of the contract's own token (NTN) and no `msg.value`. Coin never leaves the accounts as stake.
- Coin enters the contract as fees (the transaction fees of each block, see above) and goes out at the end of each epoch: a treasury fee to the treasury account, the rest to each validator's liquid contract, which pays the validator's commission to its treasury and keeps the rest for the holders of its liquid token. `TestACGasFeesReachTheContract` follows 6 transfers: what they paid is, to the wei, in the contract and the liquid contracts.
- SmiloPay of an account depends on its coin balance only. A validator's treasury and a holder of liquid tokens earn SmiloPay on the coin they received, like any account. Bonded NTN earns none.

## Decided, not built yet

- **Staked coin should earn SmiloPay.** Today only the account's coin balance counts, and bonded stake is NTN in the contract, not coin. Two ways, neither built: (1) the SmiloPay of an account also counts its stake, read from the contract's state at each block (needs the contract callable from the state code, and a fixed cost per account); (2) the contract writes it. Either changes the state transition: blocks made before it would not replay. Decide with a simulation of what a validator earns.
- **London and the base fee of 0.10.1.** Autonity runs London with a minimum base fee. go-smilo keeps London off on every chain: this port took the minimum as a floor on the gas price only.
