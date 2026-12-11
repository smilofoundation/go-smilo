**TLDR:** go-ethereum 1.9.24, the seventeenth step. It brings EIP-2929 (the gas repricing of state access, "YOLO v2") into the EVM, **switched off in every network of go-smilo**, the fix of the Ethash DAG (CVE-2020-26240), snapshot journal recovery, and a faster `DeriveSha`. EIP-2929 is the part to read: it is compiled in and tested, and it is not tried with the private state, so no network should switch it on yet. No consensus rule changes for any network of go-smilo, no database format change.

## EIP-2929 (YOLO v2): in the code, off in the networks

- go-ethereum 1.9.24 adds EIP-2929 to the EVM (`6487c002f`, "implement EIP-2929"): the access list of a transaction (`core/state/access_list.go`, `core/vm/operations_acl.go`), new methods in the `vm.StateDB` interface, new gas for `SLOAD`, `SSTORE`, `BALANCE`, `EXTCODE*`, the calls and `SELFDESTRUCT`. It replaces the YOLO v1 block of the chain config: `YoloV1Block` is `YoloV2Block` (`IsYoloV2`, the precompile set `PrecompiledContractsYoloV2`).
- It is on only where `YoloV2Block` is set. None of go-smilo's networks sets it, and `params/yolo_inactive_test.go` checks that the nine chain configs of `params` have it off (it fails if one gets it).
- It is **not** tried with the private state. The access list is on `evm.StateDB`, and a contract call of the private state has its own state, so a network which switched `YoloV2Block` on would price private calls by the public access list. Do not set `YoloV2Block` in a genesis or `--yolov2` (the flag is not in go-smilo).
- That it works at all is tested: `core/vm/runtime/eip2929_test.go` runs code which reads one slot twice with the fork on and off, and the gas differs by 600 (2100 + 100 against 800 + 800), as the EIP says.
- `ActivePrecompiles()` is on the EVM, and our `precompile()` (which also has the Autonity contract's `checkEnode`) takes the YOLO v2 set. The transaction environment warms the access list at the start of a transaction (`core/state_processor.go`), `evm.create` adds the new contract's address.

## Security

- **CVE-2020-26240** (the Ethash DAG generation, wrong proof of work in an epoch estimated for January 2021): fixed here by using 64 bit indexes in `consensus/ethash/algorithm.go` (`#21793`). It concerned Ethash miners only: the chains of go-smilo run Sport, SportDAO, Istanbul or Tendermint. The fix is in because the file merged.
- CVE-2020-28362 (a flaw of Go before 1.15.5; go-ethereum 1.9.24 is released with Go 1.15.5): our CI builds with Go 1.26, our Docker images with 1.25.
- CVE-2020-26264 (a client crashes a LES server, only with `--light.serve`) is fixed in 1.9.25, and is checked in that step.

## The regression repository

- The Docker specs are in another repository (`smilofoundation/go_smilo_regression`), and they build against this code. go-ethereum 1.9.24 removes `common.ToHex` (`#21610`), which `src/container/utils.go` of that repository used to read the speaker of a block: the specs did not compile. The branch `feature/geth-1.9.24` of that repository (commit `b919c50`) uses `hexutil.Encode`, and CI of this pull request takes the branch of the same name. **It has to be merged no later than this pull request**, or the `regression` job of every later pull request fails to build.

## Snapshot journal (only with `--snapshot`)

- The format of the snapshot journal changes (`#21594` and the commits after it). The snapshot is off unless `--snapshot` is given. Checked on binaries of `v1.9.23.0` and of this branch, one data directory of a `--dev` chain, `--snapshot` throughout, old then new then old then new:
  - this release reads the journal which `v1.9.23.0` wrote (it logs `Failed to load new-format journal`, then takes the old format) and writes the new one;
  - `v1.9.23.0` can not read the new one: it logs `Failed to load snapshot, regenerating` and **rebuilds the snapshot**, which on a big state takes a while; the chain is not touched, and blocks were sealed all the time;
  - this release on a journal which `v1.9.23.0` wrote after that logs `Failed to resolve the journal version` and goes on.
- So going back to an older release costs a snapshot rebuild with `--snapshot`, and nothing without it. The database of the chain has no format change: a `--dev` data directory of `v1.9.23.0` opens in this release without an upgrade line and keeps its contract, and `v1.9.23.0` opens it again afterwards (checked).
- Config files load both ways between `v1.9.23.0` and this release (checked: no new key).

## From go-ethereum

- The snapshot journal recovers better (by the titles of the commits: the recovery of the journal is improved and a fault with an old journal of a generating snapshot is fixed, the generator marker is updated in step with the flushes, one more diff layer is kept, and snapshot iteration is off until the snapshot is complete: `#21594`, `e6402677c`, `7b7b327ff`, `#21730`, `43c278cdf`). `SetHead` calls the new `SetHeadBeyondRoot(head, root)` (our locks, `chainmu` then `mu`, are in it): a rewind with snapshots goes back further than the disk layer.
- `core/rawdb/chain_iterator.go` is go-ethereum's again (`#21331`): transaction indexing and unindexing are tracked and can be interrupted. Our file already had the two later fixes of the tail (it is written even when the last batch is empty), and they are kept.
- `DeriveSha` is faster (`#21728`, with `rlp.AppendUint64`); the roots are the same.
- The trace logs show `returnData` as a hex string (`#21715`). The console does not exit on ctrl-c, only on ctrl-d (`#21660`). A nil dereference in `AccountRange` is fixed (`#21710`). The report of block insertion has the right interval (`#21723`). The check of a Ledger's version is fixed (`#21733`).
- `cmd/devp2p` prints the results of its tests as TAP (`#21760`), with more test chain files. `p2p/simulations/adapters/exec` has fixes (`#21801`). `common.ToHex` and `ToHexArray` are gone (`#21610`).
- The vendored go-ethereum is v1.9.24. `go.mod` keeps `golang/protobuf` as it was.

## Kept as go-smilo has it

- Whisper (go-ethereum removes it in 1.9.21): the merge is made against 1.9.24 with the removing commits reverted.
- `les`, `light`, the miner, `accounts/abi` and `cmd/evm`. `#21743` (`accounts/abi/bind`: the error of a call is returned again) mends a regression of go-ethereum's rework of the `abi` API, which we don't have: our `BoundContract.Call` returns the error right after the call, so it has the fault neither.
- `tests/init.go` and the YOLO networks: the YOLO v2 flag, genesis, bootnodes and chain config are not in go-smilo, as the v1 ones were not.

## Not taken

- `les`: the `clientPeerSet` and `serverSet` removal (`#21566`), `lespay` and the fix of the simulations with it. The miner test race (`#21664`), the oss-fuzz script and the stack trie fuzzer (`tests/fuzzers`), which need a module that is not vendored.

## Tests

- `params/yolo_inactive_test.go` and `core/vm/runtime/eip2929_test.go` (above).
- Upstream's: the access list, the EIP-2929 gas in `core/vm` and `core/vm/runtime`, the snapshot journal (`core/blockchain_snapshot_test.go` and the snapshot tests), the stack trie, the rewind tests of `SetHead`, the TAP output of `utesting`.
- Two of our own test calls follow the new signatures: `snapshot.New` has a `recovery` flag, and the `Execute` calls of the runtime tests take our `IsPrivate`.

## Checked

- Unit tests of all packages (96 packages), the byzantine validator tests and the end to end tests (Tendermint, Sport lottery, the network flags): all at exit 0 in the one run of the chain, which I started after the two fixes below.
- Two test files of ours did not compile after the merge: `core/vm/runtime/runtime_test.go` (the new `IsPrivate` argument of `Execute`) and `core/state/snapshot_smilopay_test.go` (the `recovery` flag of `snapshot.New`). My first vet said nothing about them, because the wrapper of my command line reformats `go vet` into a line such as `Go vet: 1 issues`, which my filter did not match; the new test of this pull request found the first one. They are fixed, and I vet with `rtk proxy go vet` now.
- `TestTendermintStartStopFPlusTwoNodes`.
- The end to end networks again with the even validators on the released `v1.9.23.0` and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs, with the fixed harness of the regression repository (the first attempt did not build: `common.ToHex`).
- Binaries of `v1.9.23.0` and of this branch: config files load both ways; a `--dev` data directory of `v1.9.23.0` opens without an upgrade line and keeps its contract, and `v1.9.23.0` opens it again; the `shh` module is there; the snapshot journal behaviour above.
- `core/vm/runtime/eip2929_test.go`: 600 gas more with the fork on, as computed. `params/yolo_inactive_test.go` passes; it was not run against a changed config.
- Not run: EIP-2929 with the private state (see the first section), an Ethash chain (only upstream's unit tests of the DAG), and the DAG generation of the 64 bit fix itself (a DAG of the real size takes gigabytes).
