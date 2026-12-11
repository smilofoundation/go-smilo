**TLDR:** `geth --sport` and `geth --testnet` start again. Their forks are now all on from the first block. **This changes the rules of both presets.** It also fixes a flaky console test.

## The fault

- Both stopped with `unsupported fork ordering: homesteadBlock not enabled, but eip150Block enabled at 2`.
- `v1.9.7.0` brought go-ethereum's check of the fork order. The presets had no Homestead block, and EIP155 at 0 before EIP150 at 2.
- No test started either of them.

## The rules which change

```
fork            before   now
Homestead       never    0
EIP155          0        0
Byzantium       1        0
EIP150          2        0
EIP158          3        0
Petersburg      4        0
Constantinople  5        0
```

- `SixtySixPercentBlock` is unchanged (2000000 for `--sport`, 310000 for `--testnet`). Istanbul stays off.
- Genesis blocks are unchanged: `0xe6ff2936…` and `0x853e0fbd…`, as in `v1.9.2.5`.
- The fork ID of `--testnet` changes, with its test vectors.
- Smilo runs no chain today.

## Upgrading a data directory

- One on which `v1.9.7.0` to `v1.9.13.0` failed to start works.
- One with blocks from `v1.9.2.x` takes the new rules **without a rewind or a warning**. Its blocks were made under the old rules, so a node syncing them from the start may reject them. Start such a chain again.

## Tests

- `core`: every preset sets up a new database and starts again on it, with its genesis hash.
- `cmd/geth`: `--sport` and `--testnet` start twice on a data directory.
- `consensus/e2e`: a network with each preset's genesis and rules, with test validators, produces blocks and processes public and private transactions.
- Docker spec: each flag in a container (branch `miguel/sport-preset` of the regression repository).
- The first three fail with the old configs.

## Also in here

- `TestSignAndSleepBlocks` was flaky: `personal.newAccount` returns before the account manager has the account. It failed 79 of 100 runs on one CPU, and none after.

## Not covered

- The presets' own validators: their keys are not here.
- Whether peers on `v1.9.2.x` and on this release still connect.
- `--rinkeby` and `--goerli` start, but don't build Ethereum's genesis blocks, as before.
