**TLDR:** go-ethereum 1.9.14, the seventh step. Consensus errors are separated from EVM errors, transactions are indexed in the background, and four faults which go-smilo had before are fixed. No consensus rule changes.

## Faults fixed which earlier releases have

- **Value to a new account:** `eth_call`, `eth_estimateGas` and block tracing failed with `insufficient balance for transfer`. From at least `v1.9.7.0`.
- **Clique:** no block go-smilo sealed was recognised as its signer's, so a chain stopped after block 1. The line dates from 2019.
- **`--dev`:** no transaction was mined.
- **`--memprofilerate`, `--blockprofilerate`:** upstream's handling of the old names would have overwritten them with the new flags' default.

## Behaviour which changes

- **`eth_call`** of a call which reverts or fails now returns an error, with the revert reason. It returned the data without an error.
- **`eth_estimateGas`** with a gas price is capped by what the sender's balance and SmiloPay can pay.
- **Flags:** `--rpc*` become `--http*`, with `--ws.*` and `--pprof.*` alike. The old names work and warn.
- **Removed:** `--override.istanbul` and `--override.muirglacier`, as upstream did. A node started with them stops.
- **New:** `--txlookuplimit`. It is off by default: every transaction stays indexed.
- **Clique data directories** of earlier releases hold a block 1 which does not verify, and stay there. Start them again.

## Kept as go-smilo has it

- State transition: private transactions, SmiloPay and the Autonity fee. Only what it returns changes.
- The miner. Upstream's switch for the empty pre-sealed block is left out.
- `accounts/abi` is ahead and keeps its code. The light client (`les`).
- No discovery bootnodes or checkpoints of Ethereum.
- `--testnet` is Smilo's test network: upstream's deprecated Ropsten alias is left out.

## Fixes taken from later releases

- `0b3f3be2b`: the revert reason of `eth_call`. With 1.9.14 alone a reverted call returns empty and no error.
- The transaction indexer: `0185ee099`, `9d25f3426`, `19d7a37ab`, `94ab4ea34`, `69686fa32`. It could not be stopped, hashed transactions from raw bytes, and read blocks removed by a rewind.

## Tests added

- Value to a new account: calls, estimate and tracing, in `eth`, end to end and as a Docker spec.
- The revert reason, and an estimate within the sender's SmiloPay.
- End to end: a creation which reverts and one which runs out of gas. All nodes agree on status and gas used.
- Clique: a block sealed through a wallet's way of signing has its signer.
- `--dev` mines two transactions.
- Each fails without its fix.

## Checked

- Unit tests, the byzantine validator tests, end to end, `TestTendermintStartStopFPlusTwoNodes` and all 41 Docker specs.
- The Docker specs need the branch of the same name: they use the new Go names of the HTTP flags.
- Networks of `v1.9.13.0` and this branch, two nodes each, run Sport and Tendermint, private and failing transactions included.
- A config file written by `dumpconfig` of `v1.9.13.0` loads, and the old flag names open the same endpoints.
