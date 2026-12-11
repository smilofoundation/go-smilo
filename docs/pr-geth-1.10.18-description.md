# Update go-smilo to go-ethereum 1.10.18

**TLDR:** go-ethereum 1.10.18 (148 commits, 435 files, most of the lines are the regenerated `signer/fourbyte` data) on go-smilo, with the JS tracer, the solc integration and the Merge parts left out. **It changes no rule of any chain and no database format beyond 1.10.17's: the state roots of the earlier releases still hold.** It does take away `eth_compileSolidity`, `eth_getCompilers` and `admin_setSolc` (go-ethereum removed its solc and vyper integration), and it raises the Go language level of the module from 1.15 to 1.16, as upstream did. To be tagged `v1.10.18.0`. Needs `v1.10.17.0` (pull request #151) merged first (it is, `687ad11cb`). **It carries the miner fix of #150 (a validator could miss its sync event at start): that pull request is closed in favour of this one, its commit is in this branch.**

## What changes

- **The freezer is untied from the chain** (`1941c5e6c`): `Freezer` is a plain ancient store and `chainFreezer` runs the background freezing of blocks. Ours keeps what go-smilo's freezer had: Quorum's immutability threshold, and the background thread is stopped before the tables are closed (see below).
- **Snapshot repair** (`0914234d1`, `59ac229f8`, `86d547707`): the snapshot generator finds the storage snapshots of accounts which are gone and removes them, `geth snapshot inspect` shows the diff layers, and a race of the snapshot is fixed.
- **A finalized block** (`e6fa102eb`): the `finalized` block tag, `SetFinalized`, `CurrentFinalizedBlock` and its head marker in the database. Nothing in go-smilo sets it (the engine API does), so the tag finds no block; the chains of go-smilo have instant finality and this release does not make the head the finalized block.
- **Debug and database tools:** `debug_dbGet`, `debug_dbAncient`... (`16701c516`, `internal/ethapi/dbapi.go`), `debug_getRawReceipts` (`ae7d834bc`), `geth db check-state-content` (`e0a9752b9`), raw fields in GraphQL (`29a6b6bca`, `d73df893a`).
- **Smaller:** the snap sync sorts its trie node heal requests by path (`646503208`), the ABI parser checks field names and the case where all the fields are indexed (`af02e9792`, `345b1fb82`), `ioutil` is gone from the code (`io` and `os`), the EVM does not report the memory after the opcode when tracing (`97f308a98`) and `Memory.Set32` is faster, the disk space monitor doubles its limit (`53304ff6c`), `geth init` opens the databases with the ancient directory (`b3af0a553`), the required-blocks regression of 1.10.17 is fixed (`ecae8e4f6`: the flag is `EthRequiredBlocksFlag` in the code).
- **PUSH0 (EIP-3855)** (`3b967d16c`) exists as an opcode which only `vm.Config.ExtraEips` can switch on: no fork and no flag of go-smilo does.
- **Command line:** the flags are grouped (`344d6f95c`): `geth db ...` and `geth snapshot ...` take the network flags of go-smilo (`--testnet`, `--rinkeby`, `--goerli`, `--sport`) and the data directory flags.
- **Go language level 1.16** in `go.mod` (it was 1.15): upstream's assets of the JS console use `//go:embed` (`7ab15490e`). The next releases move it to 1.17, 1.18 and on, as upstream did.

## Not taken, with the reason

- **The goja JS tracer** (`bf693228a`, `ba47d800b`: it also drops the duktape engine): it replaces the duktape engine of the JS tracers and needs go-ethereum's new tracer API (`eth/tracers/api.go`), which go-smilo does not have: the debug API of go-smilo is its own (`eth/api_tracer.go`). The duktape tracer stays, with the two new methods of the tracer interface (`CaptureTxStart`, `CaptureTxEnd`) doing nothing. Its tests, assets and `internal/jsre` stay as they were.
- **The solc and vyper integration** is not taken, because upstream removed it: `eth_compileSolidity`, `eth_getCompilers`, `admin_setSolc`, `abigen --sol/--vyper`. `--solc` stays on the command line (and `SolcPath` in the config file), warns and does nothing. `abigen --combined-json` is what to use (it is how the bindings of the contracts were made).
- **`--remotedb`** and `ethdb/remotedb`: a read-only database over RPC, not needed.
- **The Merge:** the engine API changes (`4a4d53105`, `cc9fb8e21`, `34bda5eae`), `GetSealingBlock*` of the miner, `SetCanonical` and `InsertBlockWithoutSetHead`, the `Random` opcode, the recovery of the state by the beacon (`7f6f01d46`), and the Merge tests of the blockchain (`TestInsertKnown*Merging`, `TestSetCanonical`) which came back with the merge and were taken out again.
- `cmd/devp2p`, `signer/fourbyte` and its data (about 270,000 lines of the diff), the `evm t8n` tool, `cmd/clef`, `internal/build`, `les`, `light` and the `miner` of go-ethereum stay as ours; `core/headerchain.go` too.
- `ethclient.PeerCount` of upstream returns a `uint64`; ours (from Quorum) returns a `uint` and stays.

## Fixed here, found while merging

- **The skeleton panicked on a header which was gone** (`TestSkeletonSyncExtend`, all of 3 runs before the fix, a panic of the whole `eth/downloader` test binary): upstream's `Header.Hash()` does not mind a nil header and ours dereferences it, and the skeleton reads headers it has already moved past. `skeletonHeaderHash` is the nil safe hash it uses now (three places).
- **`--minblocksemptymining` lost its default** (found by `make test-e2e`: `TestSportLottery` timed out at block 3 on two runs, 1.10.17 passes it): upstream's `BigFlag.Apply` starts from zero and the flag of go-smilo has a default of 20,000,000, so the Sport and SportDAO nodes made no empty block and waited for transactions. `BigFlag.Apply` keeps a copy of the declared default now; `TestBigFlagKeepsItsDefault` fails without it, and `geth --dev|--testnet|--rinkeby|--sport dumpconfig` of this release and of 1.10.17 are the same, value by value.
- **goja is upstream's** (`20220405`, with `regexp2` and `sourcemap` which it needs, and its new packages `unistring`, `ftoa`): the console test of 1.10.18 expects its error columns. It loads the `sourceMappingURL` comment of a script and fails when the file is not there: the last line of `bignumber.js` and `web3.js` is cut off (upstream's embedded copies have none), and the completion test lists `__proto__` as upstream's does.

- The new freezer (`chain_freezer.go`) closes its tables before it stops the background thread, and that thread can write to a closed table: ours stops the thread first and waits for it, as go-smilo's freezer did. The freezing threshold is `params.GetImmutabilityThreshold()` (Quorum's) and not upstream's constant.
- `geth init` and `--genesis` open the databases with the freezer (the ancient directory flag), as 1.10.18's `init` does.
- The vendored go-ethereum module is 1.10.18 (the version line, two lines of `go.sum` and 189 vendored files); `build/regression.mod` follows.
- `TestCall` of `accounts/abi/bind` has one case more upstream ("interface unpack error") which needs the newer `Call(opts, results *[]interface{}, ...)` and `abi.Copy` of `accounts/abi`; ours has neither, so that case is not taken.
- The release test (`TestVersionNumbersAreTheLastRelease`) was extended in 1.10.17: the last release line of `CLAUDE.md` is `v1.10.18.0`.

## Verified

Local, on the tree of the branch (the last unit run, before the last four edits, then the packages of those edits again):

- Unit tests of every package except `consensus/test`: 124 packages pass and 56 have no test files; one failed, `whisperv6.TestMessageSeal` (a proof of work search of one second which found 17.7 where 64 is expected, on a loaded machine): it waits for the work time it needs now (up to 16 seconds). I could not make the old test fail on one loaded core (6 of 6 runs pass), so this is a precaution. The packages `cmd/...`, `whisper`, `eth/downloader`, `console`, `internal/jsre`, `accounts/...`, `core`, `params` and `miner` pass again after the edits.
- New tests of ours: `TestBigFlagKeepsItsDefault` (fails without the fix), `TestSkeletonSyncExtend` of upstream's fails every time without the nil safe hash (it panicked 3 of 3 runs).
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass (before the `BigFlag` fix `TestSportLottery` failed 2 of 2 runs).
- A network of `v1.10.17.0` and this binary (every second node old): `TestSportPresetNetworks` and `TestTendermintPrivateTransactions` pass; `TestSportLottery` failed once (stuck at block 20 of 24 after 204 seconds, "ERROR WHEN comparing proposedBlockHash" in the logs) and then passed 3 of 3 runs alone at 40 seconds. I did not find why it was slow once.
- Old and new binary compared: the flags of `--help` are the same, the config of each loads in the other, `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` has the same values, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- The dormant parts (the beacon sync, the `finalized` tag, `debug_db*`) have no test of ours.
- The `finalized` tag and `debug_db*` calls were compiled and not exercised by a test of ours.
- The dormant beacon sync (1.10.17) changed again in this release (`skeleton.go`): no test beyond upstream's own unit tests.
