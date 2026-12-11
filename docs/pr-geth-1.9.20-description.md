**TLDR:** go-ethereum 1.9.20, the thirteenth step. Contract code is stored under a new key, chain rewinding is rewritten (`SetHead` replaces `Rollback` and the repair at start), and block and receipt roots are computed by a hasher which is passed in. The database format changes in one direction: the database version goes from 7 to 8 at the first start, and `v1.9.19.0` refuses to start on it. No consensus rule changes.

## Database format

- Contract code is stored under the prefix `c` and the code hash, not under the bare hash (go-ethereum `#21080`, `codePrefix` in `core/rawdb/schema.go`).
- Databases of earlier releases still work: `rawdb.ReadCode` tries the old key first, then the new one. Nothing is migrated.
- The database version is 8 now (7 before). The first start logs `Upgrade blockchain database version from=7 to=8`, and an earlier binary then stops at start: `database version is v8, Geth 1.9.19-stable only supports v7`. Checked on binaries of `v1.9.19.0` and of this branch, with a contract deployed by the older one and read by the newer one. Going back needs a copy of the data directory made before.
- Every reader and writer of code in go-smilo goes through `rawdb` (checked by search: none read or wrote by the raw hash). The light client takes the new layout too.

## From go-ethereum

- Chain rewinding is unified and tested for its corner cases (`#21409`): `SetHead` handles all of them, a node whose head state is missing at start rewinds with `SetHead` instead of the old repair, and `BlockChain.Rollback` is gone (the downloader rewinds with `SetHead`).
- `eth/sync.go` decides the sync mode with the recorded pivot. This replaces go-smilo's old re-enabling of fast sync after a rewind below the sync point, which dated from the first commit.
- Downloader: the rollback point of a header import is block 1 for chains shorter than the fast sync safety net, where it stayed 0 (`9f7b79af0`).
- Fast sync writes block bodies with fewer lookups (`1b5a867ee`), answers `GetNodeData` with the sync bloom (`0f4e7c9b0`), and the snapshot generator keeps a shallower disk layer while it runs (`3ee91b9f2`).
- discovery: v4 does not drop unverified nodes when the table is almost empty (`7b5107b73`).
- The freezer only logs loudly when it truncates many items (`5655dce3b`).
- GraphQL has `chainID` (`341f45108`).
- `metrics`: meters are updated without a lock (`f3bafecef`), the meter's counter is swapped to zero when it is read and aligned for 32 bit platforms (`4e54b1a45`), reorgs are metered in more detail (`0bdd295cc`). The vendored module is v1.9.20.
- `types.NewBlock` and `types.DeriveSha` take a hasher. All callers of ours (the four engines, the miner snapshot, genesis, the light client, tests) pass `new(trie.Trie)`, which gives the same roots as before.

## Kept as go-smilo has it

- The freezer stops with `close(quit)` and a wait, not a blocking send. The freezer threshold is `params.GetImmutabilityThreshold()`, set when the freezer is made (after the flags are read). Upstream's `threshold` field and `Freeze` hook for tests are in.
- `SetHead` takes both locks: `chainmu` (upstream's) and `mu` (ours), in that order, which is the order of the insert path. None of its callers holds either.
- The check of the private state at start (`Head private state missing, resetting chain`).
- `les` and `light`, a generation behind. Only what 1.9.20 needs is taken: the hasher in `les/odr_requests.go`, the new code key in `light`, `SetHead` in the interface of `les` and `Rollback` in the fetcher's interface.
- The miner, which only gets the hasher argument. The trusted checkpoints of Ethereum's networks.

## Not taken

- `evm t8n` output changes, the CHT updates for 1.9.20, the Go 1.15 bump of upstream's CI files, and the `les` test fix `54add4255` (no such test here).

## Security

- CVE-2020-26265 (consensus flaw: a deleted account's balance came back to an account created again at the same address) is fixed in go-ethereum 1.9.20. The fix was in go-smilo since an earlier step, `TestDeletedAccountBalanceNotRevived` guards it, and this merge brings the same lines.
- Advisories with this release in their vulnerable range, by range: CVE-2020-26264 (a client crashes a LES server with `GetProofsV2`, fixed in 1.9.25) only concerns nodes started with `--light.serve`, and its fix is checked in the 1.9.25 step. CVE-2020-26240 (Ethash DAG) concerns Ethash miners only: go-smilo's chains run Sport, SportDAO, Istanbul or Tendermint. CVE-2020-28362 is a flaw of Go before 1.15.5: our CI builds with Go 1.26, our Docker images with 1.25.

## Tests

- `core/state/code_prefix_test.go`: code under the bare hash is read, code written now has the prefix and no bare key, a database opened again reads both. Fails when the old key is not read.
- `cmd/geth/dev_test.go` `TestDevModeContractSurvivesRestart`: a contract deployed on a persistent `--dev` chain is found, with its code, and answers a call after the node is stopped and started again. Fails when code under the new key can't be read.
- `les`: the light server finds code under the new key (`TestGetCodeLes2`, `TestGetStaleCodeLes2`, `TestGetStaleCodeLes3`, `TestOdrContractCallLes2` failed before the fix in `les/handler.go`).
- Upstream's: `core/blockchain_sethead_test.go` and `core/blockchain_repair_test.go` (rewind corner cases, with the freezer), trie sync with the new key, discovery, downloader, graphql.

## Checked

- Unit tests of all packages (93 packages), the byzantine validator tests, the end to end tests (Tendermint, Sport lottery, the network flags) and `TestTendermintStartStopFPlusTwoNodes`. The first run of the unit tests found three faults of this port, fixed in this pull request: the light server did not find code under the new key (four `les` tests), `light`'s test backend read the old key (one `light` test), and `core/rawdb`'s test could not be built (an import cycle through `trie`). The second run of all packages was clean, and `cmd/geth` was run again as a package after its new test.
- The end to end networks again with the even validators on a binary of `v1.9.19.0` and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- Binaries of `v1.9.19.0` and of this branch on one `--dev` data directory: a contract deployed by `v1.9.19.0` has its code and answers a call in this branch's binary, which logs `Upgrade blockchain database version from=7 to=8` and deploys a second contract; `v1.9.19.0` then stops at start with `database version is v8, Geth 1.9.19-stable only supports v7`.
- The new Go tests were run without their fix first, and fail: the code layouts (old key not read) and the restart of a persistent chain (new key not read). The `les` tests failed in the first run before the fix. The Docker specs were not changed.
- Not run: the light client (`les`) on a network, beyond its unit tests, and a chain with a long history (the code of an old chain is all under the old key, and reading it is only covered by the unit test).
