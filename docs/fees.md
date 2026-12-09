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

## Blobs (the Cancun fork)

Only a chain with `cancunTime` in its configuration has blob transactions (EIP-4844); nothing below changes for a chain without it. A blob transaction pays its gas as above, and its blob gas on top: the blob gas of the transaction times the blob gas price of the block (`excessBlobGas` of the header). The blob fee follows the gas fee:

- It is taken with the gas up front, in SmiloPay and in coin, and is never given back: the blobs are paid for whether the transaction succeeds or not.
- **Tendermint, SportDAO or Istanbul with an Autonity contract:** the blob fee goes to the contract with the fee of the gas.
- **Sport, gas refunded:** the blob fee is paid in SmiloPay only, the coin comes back with the deposit of the gas.
- **Everywhere else:** the coin of the blob fee is burned, as EIP-4844 has it.
- A transaction pool refuses a blob transaction whose sender lacks the SmiloPay for the gas and the blob gas at the fee caps.

## The lowest gas price

- With an Autonity contract, a block can't carry a transaction below the contract's minimum gas price. For Tendermint with the contract of 0.10.1 that is its minimum base fee (`getMinimumBaseFee`, `minBaseFee` of the genesis): go-smilo has no base fee (London is off), the number is a floor on the gas price.
- Sport has no such rule: only each node's transaction pool has a floor. A block producer can include transactions at price 0.
- Private transactions must have gas price 0, so SmiloPay does not limit them. An Autonity chain which takes them needs a minimum gas price of 0.

## Simulated calls (`eth_call`, `eth_simulateV1`)

A simulated call runs the same state transition as a transaction, so it pays in SmiloPay like one and gets the same gas used as `eth_call`.

- **No gas price given:** the call is free, whatever the sender has. The base fee of its block is 0.
- **A gas price (or fee cap) given:** the sender needs the SmiloPay and the coin for the gas limit at that price, also in a simulation. A state override can not give SmiloPay (it has no field for it).
- **`eth_simulateV1` with `validation`:** the base fee is the one of the protocol (none before London) and the nonce, the fee cap and the funds are checked as for a block. Without it the base fee is 0 and the nonce is not checked.
- **`eth_simulateV1` runs on the public state only.** A call with `privateFrom`, `privateFor` or `restriction` is refused with a clear error (code -32602). A contract which only exists in the private state is an empty account to it.

## Changes

- Before `v1.9.7.4` a Sport chain with refunds destroyed the coin deposit of unused gas, no chain gave back SmiloPay for unused gas, and a block could carry a private transaction with a gas price, which splits the chain.
- Blocks made before these changes don't replay to the same state.

## Staking with the contracts of 0.10.1 and 0.12.0

- Stake is not coin. `bond` takes an amount of the contract's own token (NTN) and no `msg.value`. Coin never leaves the accounts as stake.
- Coin enters the contract as fees (the transaction fees of each block, see above) and goes out at the end of each epoch: a treasury fee to the treasury account, the rest to each validator's liquid contract, which pays the validator's commission to its treasury and keeps the rest for the holders of its liquid token. `TestACGasFeesReachTheContract` follows 6 transfers: what they paid is, to the wei, in the contract and the liquid contracts.
- 0.12.0 pays the validator's own share (its self bonded stake) to its treasury at once, and the delegated part to its liquid contract (rewards are pulled from there). The contract counts each share in a `Rewarded` event: `TestACGasFeesReachTheContract` adds what the contract still holds to the sum of those events.
- **The vote of a validator to the oracle contract is free.** A successful `vote` is refunded in full, the coin and the SmiloPay of the gas it used, and the contract gets nothing from it (`TestOracleVoteIsFree`). A failed vote, any other call, and every contract creation pay as usual.
- SmiloPay of an account depends on its coin balance only. A validator's treasury and a holder of liquid tokens earn SmiloPay on the coin they received, like any account. Bonded NTN earns none.

## Decided, not built yet

- **Staked coin should earn SmiloPay.** Today only the account's coin balance counts, and bonded stake is NTN in the contract, not coin. Two ways, neither built: (1) the SmiloPay of an account also counts its stake, read from the contract's state at each block (needs the contract callable from the state code, and a fixed cost per account); (2) the contract writes it. Either changes the state transition: blocks made before it would not replay. Decide with a simulation of what a validator earns.
- **London and the base fee of 0.10.1.** Autonity runs London with a minimum base fee. go-smilo keeps London off on every chain: this port took the minimum as a floor on the gas price only.
