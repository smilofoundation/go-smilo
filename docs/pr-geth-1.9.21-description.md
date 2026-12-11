**TLDR:** go-ethereum 1.9.21, the fourteenth step. It adds `debug.traceCall`, makes the call tracer report revert reasons, and brings fixes for memory use of the state and trie. go-ethereum removes whisper in this release: go-smilo keeps it. Two fixes of upstream reach code of ours which was not merged, and are applied by hand. No consensus rule changes, no database format change.

## Behaviour which changes

- `debug.traceCall(args, block, config)` traces a call on top of a block, with the public and the private state of go-smilo. When the state of the block is not there, it is recomputed, and the header comes from the block (go-ethereum leaves it nil there, which the EVM context can not take).
- The call tracer (`callTracer`) reports the revert reason, and an error for a failed internal call.
- `personal.sign` in the console called the bridge's `unlockAccount` function. It calls its own now (`#21503`).
- A JSON-RPC message which is `null` is treated as any other invalid message (`#21497`).
- Ledger accounts of the legacy derivation paths show in `accounts/usbwallet` and in the signer (`#21517`).
- The downloader's block cache starts at an initial size and grows to its maximum of 1024 items (`#21366`), and the queue stats are logged once a minute (`#21455`).

## From go-ethereum

- The trie is prepared for sync by path (`eeaf19163`), and the memory use of state and trie is stabilised and a memory leak fixed (`d8da0b3d8`, by its title: the commit has no text).
- `go.mod` moves `goja` (the console's JavaScript), `goleveldb` (the database), `x/net`, `x/text` and `x/sys`, as go-ethereum's does. Vendored, and in `build/regression.mod`. The new `x/sys` needs the package `internal/unsafeheader`.
- Computing the transaction environment takes a block, not a hash (`computeTxEnv(block, ...)`), as the new tracer needs.

## Whisper stays

- go-ethereum 1.9.21 deletes whisper (`d54f2f2e5`, `066c75531`, `86bcbb0d7`). go-smilo ships it: the node registers it, `--shh` and the `shh` console module are there, and its tests are part of this repository. Nothing of it changes in this pull request.
- The merge was made against go-ethereum 1.9.21 with those three commits reverted. The first attempt, on the plain release, took whisper out of `cmd/geth`, `cmd/utils` and `mobile` without one conflict.

## Fixes of go-ethereum applied to code we kept as ours

- `accounts/abi`: an array of static tuples had the wrong size (`tuple[2]` of two 32 byte words: 64, where 128 is right), `getTypeSize` in `type.go` (`12d857032`). `TestGetTypeSize` is upstream's and fails without the fix.
- `accounts/abi/bind/backends`: `AdjustTime` of the simulated backend refuses a block which has transactions (it added them a second time), `92b12ee6c`. `TestNewSimulatedBackend_AdjustTimeFail` is upstream's, with our `SendTransaction` arguments, and fails without the check. Its helper uses the least block gas limit our chain accepts: a commit of the simulated backend panics with 10 million, which was so before.

## Kept as go-smilo has it

- `les` and `light`, a generation behind. The accounts of the light client keep our code.
- `accounts/abi` and its bind package otherwise, and `cmd/evm`.
- The private state: `computeTxEnv` and `traceTx` return and take both states, as they did.
- The trusted checkpoints of Ethereum's networks.

## Not taken

- The CHT updates (`dc681fc1f`), and the renames and doc cleanups of the bind package (`c5d28f0b2`).

## Security

- Advisories with 1.9.21 in their vulnerable range, by range, and not fixed here: CVE-2020-26264 (a client crashes a LES server with `GetProofsV2`; fixed in 1.9.25) concerns nodes started with `--light.serve` only, and will be checked in the 1.9.25 step. CVE-2020-26240 (Ethash DAG) concerns Ethash miners only. CVE-2020-28362 is a flaw of Go before 1.15.5: CI builds with Go 1.26 and the Docker images with 1.25.

## Tests

- `cmd/geth/dev_test.go` `TestDevModeTraceCall`: `debug.traceCall` on a `--dev` chain, at `latest` and at a block number, returns the value a contract returns.
- Upstream's: the call tracer with a revert reason and with a failed internal call, the trie sync tests with the new interface, the downloader queue, and the null JSON-RPC messages.
- `TestGetTypeSize` and `TestNewSimulatedBackend_AdjustTimeFail`, above.

## Checked

- Unit tests of all packages (93 packages) needed three runs, and all of the failures are told here. The first run did not build the tests of `core/state` and `trie`: duplicate imports which the merge left in two test files, fixed. The second run failed once in `p2p/discover` `TestUDPv4_findnode` (a `Ping` where it expected a second `Neighbors` packet, `index out of range`). That package is not changed by this pull request and its tests passed in the run of 1.9.20. The test passed 440 of 440 repeats (120 one after another, 320 with 8 processes at once), so the cause is not known: a timing failure under the load of the whole suite is the likely one, and it is not shown. The third run of all packages was clean.
- The byzantine validator tests and the end to end tests passed in the first full run, on the code of this pull request before the two test files were fixed (the code they run is the same). `TestTendermintStartStopFPlusTwoNodes` passed on the final tree.
- The end to end networks again with the even validators on a binary built from the commit of 1.9.20 and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- `TestGetTypeSize` and `TestNewSimulatedBackend_AdjustTimeFail` were run without their fix first, and fail.
- `TestDevModeTraceCall` was written with the adaptation of `TraceCall`: go-ethereum's version does not build against our two states, so there is no run without it. It covers the call at `latest` and at a block number. The path which recomputes a missing state (and sets the header) is not run by any test.
- Not run: `debug.traceCall` with a private contract, a node with whisper in this release beyond its unit tests and the console modules, and the light client on a network.
