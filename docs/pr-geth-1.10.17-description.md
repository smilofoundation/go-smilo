# Update go-smilo to go-ethereum 1.10.17

**TLDR:** go-ethereum 1.10.17 (50 commits, 177 files, +10,600 and -1,800 lines of upstream's diff to 1.10.16) on go-smilo, with the fixes below. **It changes the database a little (a freezer meta file per table, the genesis allocation stored under a new key) and no rule of any chain: the state roots of the earlier releases still hold, a header and a transaction are encoded as before.** The Merge parts (Kiln, the authenticated RPC with JWT tokens, the fixes of the engine API) are not taken, as in the earlier steps. To be tagged `v1.10.17.0`. Needs `v1.10.16.11` (the Autonity release 1.1.2 and the pull request #1091 of Autonity) merged first. Includes the miner fix of #150 if it is merged before this one.

## What changes

- **Freezer tail deletion** (`538a86838`, `8c8a9e5ca`, `c3701b265`): the freezer can delete from its tail (`TruncateTail`; `TruncateAncients` is `TruncateHead` now), every table has a `.meta` file for the number of the first item, the key-value store can make a snapshot (`NewSnapshot`) and a batch with a size (`NewBatchWithSize`), and an iterator with a fixed key length. Nothing deletes from the tail yet; the legacy receipt converter (`geth db freezer-migrate`, and a warning at start-up for a database with receipts in the old format) is in.
- **Genesis allocation stored** (`7ae6c4a79`): the allocation is written with the genesis block, and a rewind to a genesis block whose state is gone commits it again. **Ours is not upstream's:** the allocation does not give the state of a Tendermint chain (the genesis deploys the protocol contracts), so `CommitGenesisState` builds the genesis again from the stored header, the stored chain config and the allocation, and refuses the result if its state root is not the one of the stored block. Databases of earlier releases have no stored allocation, and a private network has no default to recover from (as upstream).
- **Faster trie node encoding** (`65ed1a687`): the trie encodes its nodes without reflection (`trie/node_enc.go`), and `rlp` has an encoder buffer. The vendored `rlp` is 1.10.17's (`rlp/internal/rlpstruct` is new). The generated `gen_header_rlp.go` and `gen_account_rlp.go` are not taken: `Header` and `StateAccount` of go-smilo have more fields than upstream's.
- **The downloader gets the beacon sync** (`8f66ea378`, `51de2bc9d`, `e0e8bf31c`): `skeleton.go`, `beaconsync.go` and the skeleton accessors of `rawdb`. It is dormant: nothing in go-smilo calls `BeaconSync` (it is for the engine API), `LegacySync` gets no terminal total difficulty, and a peer which the skeleton drops is dropped with `DiscSyncFailed`, as the downloader does.
- **`--whitelist` is `--eth.requiredblocks`** (`dbfd39726`): the old flag stays, with a warning, and so does its meaning. Upstream's messages name the wrong flags; ours name the right one.
- **Command line:** `--fdlimit` (file descriptor limit), bash completion, `geth db freezer-migrate`.
- **A timing test of ours made patient:** `TestTransactionIndices` slept 50 ms for the chain's indexing goroutine and then asserted; it polls for ten seconds now. I did not reproduce its failure (40 of 40 runs of the old test passed on one loaded core), so this is a precaution, not a shown fix.
- **Smaller fixes:** two issues of the trie iterator (`fb2ae8e99`), `HasCode` and `HashTrieNode` of `rawdb`, `debug_traceBlock` with a hex argument, the access list cleared when a new one is set, `p2p.DiscReason` is a `uint8` and its message decodes as upstream's, the ABI selector parser (`accounts/abi`), GraphQL fee history fields, the Go version of the Dockerfile.

## Not taken, with the reason

- **Kiln** (`4f4622bc8`, `667e1c038`, `b45d82e94`): a test network of the Merge, with its flag, genesis, bootnodes and the terminal total difficulty override.
- **The authenticated RPC** (`4860e50e0`, `5079e3c6e`, `a8040bc2c`): JWT tokens, `--authrpc.*`, `--jwtsecret`, `rpc.API.Authenticated`. They exist for the engine API, and they open a second listener (port 8551) by default, which several nodes of one machine cannot share. `node`, `rpc/server.go`, `rpc/types.go`, `graphql/service.go` and `cmd/clef` stay as they were.
- `eth/catalyst` (not in go-smilo), `InsertBlockWithoutSetHead` and `SetChainHead` of the blockchain, the post-merge warning of the sync, `signer/fourbyte`, `internal/build` (go-ethereum's release tooling: a new Azure SDK), `tests/fuzzers`, `cmd/devp2p`.

## Fixed here, found while merging

- The deprecation warning of `--whitelist` said "--rpc is deprecated ... use --peer.requiredblocks", and the help text named a flag which does not exist.
- `go get` of the new go-ethereum moved thirty modules in `go.mod`: only the version line, the two lines of `go.sum` and the packages the build asked for are taken (as in the earlier steps).
- `params.TestVersionNumbersAreTheLastRelease` knew only Autonity release lines: it reads the last release line of `CLAUDE.md` for the tag and the last Autonity line for the Autonity version now, so a go-ethereum release line can follow.

## Verified

Local, on the tree of the branch:

- `go build ./...` and `go vet ./...` (compile errors: none; the lock-copy warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 121 packages pass and 56 have no test files; the two others (`cmd/geth`, `eth/downloader`) failed on a loaded machine in three timing tests (below) and pass alone. After the last edits (the flag messages, two tests) the packages `cmd/...`, `core`, `params` and `eth/downloader` were run again and pass.
- New test of ours: `TestCommitGenesisStateBuildsTheGenesisStateAgain` (a Tendermint genesis gets its contracts back, a plain genesis its accounts, an allocation which does not give the stored root is refused, nothing stored is refused).
- Old and new binary compared (`geth` of `v1.10.16.11` and this one): the config file of each loads in the other and `dumpconfig` has the same keys; a `--dev` data directory used old, new, old, new keeps its blocks and balances; the flags of both are the same except `--eth.requiredblocks` and `--fdlimit`; `--whitelist`, `--eth.requiredblocks`, `--fdlimit` and `--rpc --rpcport` start a node.
- `make test-e2e`: pass (`TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions`).
- A network of old and new binaries (every second node of the e2e networks runs the `v1.10.16.11` binary): the same three tests pass.
- The live Tendermint tests, the faulty tests of Sport and the Docker specs ran in `ci`: see the checks of this pull request.

Timing tests (said plainly): in the first full unit run `TestSkeletonSyncRetrievals` (`eth/downloader`), `TestDevModeContractSurvivesRestart` and `TestDevModeTraceCall` (`cmd/geth`) failed while a stress test loaded the machine next to the run; they passed 30 of 30 (the first) and 3 of 3 alone, and the two packages pass on a rerun. They are timing tests (a peer drop counted 100 ms after the event; 5 seconds for a node to answer).

## Not verified, said plainly

- **A database written by 1.10.17 and read by `v1.10.16.11`:** the freezer tables have a `.meta` file now and the genesis allocation is stored under a new key. The `--dev` data directory (no ancient data) went old, new, old, new; a node with frozen blocks did not. Say so before anyone goes back a release.
- `CommitGenesisState` was run in unit tests, not on a node which rewound to its genesis block.
- The beacon sync is dormant here and has no live test.
- **The contract bytecode of Tendermint chains is unchanged by this step** (not rebuilt from Solidity: no `solc`).
