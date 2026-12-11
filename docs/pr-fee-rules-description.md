Fix what a transaction costs, and a chain split with private transactions

**TLDR:** unused gas is no longer paid for, in coin or SmiloPay, and a block can no longer carry a private transaction with a gas price.

## Fees

- Sport with gas refunds returned only the deposit of the gas which was used, and destroyed the rest, although gas is meant to be free there.
- No chain gave back SmiloPay for unused gas.

## Chain split

A private transaction with a gas price left its parties and the other nodes with different balances, when refunds were off or the private code failed. The transaction pool refused such a transaction, block processing did not. A block producer could split the chain with one.

## A dropped consensus message

`HandleUnhandledMsgs` took a message out of the queue before it looked whether it should stop, and dropped it. `TestUnhandledMsgs` lost one of its 600 messages that way, once in 300 runs here. Its timeout was raised in #88 on the wrong assumption that the machine was slow.

A new test fails without the fix. A long repeat run after the fix was started but not finished, as the machine ran low on memory.

## Tests and documentation

- `core/fee_rules_test.go` pins what a transaction costs, and who is paid, on every kind of chain. All of it fails without the fix.
- `docs/fees.md` describes the rules, and records that staked coin should earn SmiloPay. That is not built yet.

## Behaviour change

Blocks which relied on the old rules don't replay to the same state. No Smilo chain is running.
