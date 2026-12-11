**TLDR:** go-ethereum 1.10.10, the twenty-ninth step: 41 upstream commits, 95 files. New: `--rpc.evmtimeout` (the time limit of `eth_call`, 5 s by default, 0 for none; **a flag only, not a key of the config file**), `abi` can read custom error types, `Receipt` has `MarshalBinary` and `UnmarshalBinary`, `debug.getHeaderRlp` and `debug.getAccessibleState`, and the transactions of an old block are shown with the signer of the fork it was made in. `TxPool.Pending` no longer returns an error. **Not taken:** upstream's rework of the shutdown of `BlockChain` (`#22853`: go-smilo has its own, and `TryLock` on our mutex would compile and break it), the Merge fields of `ChainConfig` (`TerminalTotalDifficulty`), the shutdown fix of the miner (an older design here), and the `goja` upgrade. No consensus rule changes, no database format change, no change of the config file, the commands or the flags except the new `--rpc.evmtimeout` (compared on both binaries).

## Behaviour which changes

- **`--rpc.evmtimeout`** (`633e7ef47`, `#23645`): the time limit of `eth_call` and of the two GraphQL `call` fields was 5 seconds in the code, and is a setting now: 5 s by default, `0` for no limit. Checked on a `--dev` node with a call which loops (`0x5b600056`): `--rpc.evmtimeout 1ms` answers `execution aborted (timeout = 1ms)`, the default runs until `out of gas`. **It is not a key of the config file** (`toml:"-"` in `eth/ethconfig/config.go` and `gen_config.go`): the release before refuses a key it does not know. `dumpconfig` does not print it, and the config of this release loads in v1.10.9.0 (checked).
- **`abi`** (`08e782c61`, `#23161`): ABI JSON `error` entries are parsed (`abi.Error`, `ABI.Errors`). Our `Arguments.Unpack(v, data)` is `UnpackValues(data)` upstream, so `Error.Unpack` calls that. **`bind` transact refactor** (`79b727bc8`, `#23719`): `estimateGasLimit` and `getNonce` are shared by the legacy and the dynamic fee path. The private transaction block of go-smilo (`PreparePrivateTransaction`, `createPrivateTransaction`) and `ensureContext` stay where they were: the tests of the bind package and the contract tests pass.
- **`types.Receipt`** has `MarshalBinary` and `UnmarshalBinary` (`e4f570fcc`, `#22806`); `Receipts.DeriveFields` keeps go-smilo's handling of the Autonity contract's receipt (the one without a transaction). A transaction's recipient address is copied (`4e599ee46`, `#23376`).
- **RPC output of transactions** (`48496e067`, `#23683`): `newRPCTransaction` takes the chain config and uses the signer of the block's fork, so an old block is served with the signer it was made with. **A private transaction keeps the Homestead signer** (our rule, not upstream's). `TestNewRPCTransactionSender` (protected, unprotected and private) passes.
- **New debug methods**: `debug.getHeaderRlp` (`07a5bc1b0`, `524072504`) and `debug.getAccessibleState(from, to)` (`307156cc4`, `#23646`): the first block in a range whose state is on disk. Checked on a `--dev` node (`getHeaderRlp(0)` answers 1236 characters, `getAccessibleState(0,1)` answers 0); they are the only differences of the console between the two binaries.
- **`TxPool.Pending(enforceTips)` returns the map only** (`011fe3eb5`, `#23720`; it never returned an error). The worker, the pool and the tests follow. **Go code outside this repository which calls it has to follow.**
- Fixes: the call tracer reports faults right (`b522f5e09`), the console's tab completion handles `null` and `undefined` (`a6a0609b0`), a data race in the layer flattening of the snapshot is gone (`f915f6873`), `eth/protocols/eth` counts transactions to broadcast with a counter and not an array (`0dbb3b160`), the `les` server's vflux metrics are right (`088bc3419`).
- `geth version` shows `1.10.10.0` and `GETH Version: 1.10.10-stable`; **`build/regression.mod` pins go-ethereum 1.10.10** (it also takes the module versions which go-ethereum 1.10.10 asks for: `karalabe/usb`, `go-sourcemap`; it is used by the Docker specs only). The vendored go-ethereum is v1.10.10.

## Security

- No advisory is fixed by this release. Advisories with a later fix: CVE-2022-29177 (1.10.17), CVE-2023-40591 (1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- **The shutdown rework of `BlockChain`** (`edb1937cf`, `#22853`): `chainmu` becomes a `syncx.ClosableMutex` and every writer starts with `if !bc.chainmu.TryLock()`. go-smilo's `BlockChain` has its own synchronisation (`StopInsert`, `beginInsert`, `chainmu` and `mu` taken in a fixed order, `wg.Wait` after `chainmu`), and `sync.RWMutex` has a `TryLock` (Go 1.18): the merge put upstream's lines into our file and they compiled, and would have returned `errChainStopped` whenever the lock was held. **Found by reading the merged file, not by a test**: `core/blockchain.go` is back to its text of 1.10.9 (all upstream changes in it are this rework). The removal of `HeaderChain.GetTdByHash` and `GetBlockHashesFromHash` (`#23100`) is not taken either: our `BlockChain`, `LightChain` and tests call them.
- **`TerminalTotalDifficulty`** (`53b1420ed`, replaces `CatalystBlock`): go-smilo has neither (it kept `EWASMBlock`), and a new field is a new key of the genesis file.
- **The shutdown fix of the miner** (`ee120ef86`, `28d30b51f`): go-smilo's `miner` is an older design and already closes in `Ethereum.Stop`; `miner/miner.go` and `worker.go` keep their text (only the `Pending` change is in). The `miner/stress` tools are not in go-smilo.
- **The `goja` upgrade** (`f9d683b07`): `go.mod` moves only go-ethereum. `TestCompleteKeywords` no longer lists `x.gazonk.__proto__`, which only the newer `goja` prints.
- The bytes of `internal/jsre/deps/bignumber.js` and `web3.js` (upstream only removed a source map comment): the embedded `bindata.go` is not regenerated here.
- The `evm t8n` tool's changes (`64da037e9`) and its test data, `internal/syncx` (part of the shutdown rework), docs, Travis and Dockerfile changes, the `puppeth` explorer Dockerfile, `go-critic` clean-ups of files we keep.

## Tests

- New: `internal/ethapi/rpctx_test.go` `TestNewRPCTransactionSender`.
- Adapted to go-smilo, not removed:
  - `consensus/clique/seal_test.go` passes the snapshot to `verifySeal` (its new signature).
  - `bind`'s test mocks take `PreparePrivateTransaction`, a `SendTransaction` with `PrivateTxArgs` and our `SignerFn`.
  - The new binding test of errors signs with `NewKeyedTransactor` (the simulated chain has go-smilo's chain id, not 1337).
  - `eth/filters` uses upstream's pending-block queries (with our `smilobft.FilterQuery`), the gas price test keeps our London setup, the protocol handler test calls `StateAt(root)` with our three results.
- Found by reading the diff, comparing the binaries and calling the methods: the `TryLock` problem above, and that **no console method of this release is unserved which was served before** (22 methods of the engines, the `les` server, `ethash`, `admin_reloadPlugin`, `admin_sleepBlocks`, `eth_submitTransaction` and `debug_freezeClient` answer "does not exist" over HTTP on both binaries and did before).

## Checked

- Vet of all packages: no compile error.
- The unit tests of all packages, the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of 1.10.9 and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and the three Docker spec packages (`functional`, `smilo/functional`, `tendermint/functional`): all exit 0.
- Binaries of 1.10.9 and of this branch: config files load both ways with no new key (`--rpc.evmtimeout` is not one), a `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line, the commands are the same and the flags differ by `--rpc.evmtimeout` (185 against 184), `typeof shh` is `object`, `--rpc.evmtimeout` aborts a call as above, the two new debug methods answer.
- Not run: `debug.getAccessibleState` on a pruned or fast synced node, `eth_call` with `--rpc.evmtimeout 0` on a call which never ends, a private transaction through `newRPCTransaction` on a live network (the unit test covers the signer).
