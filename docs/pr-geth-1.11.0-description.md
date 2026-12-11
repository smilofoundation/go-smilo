# Update go-smilo to go-ethereum 1.11.0 (the independent parts)

**TLDR:** go-ethereum 1.11.0 is 376 commits and 713 files, and most of it is the Shanghai fork, the Merge, the move of the transaction pool and the preparation of the path-based trie storage. **This pull request takes what does not depend on those refactors and leaves the rest at 1.10.26, as the pull requests before left the Merge: `core`, `trie`, `core/state`, `core/rawdb` (but the freezer), `eth`, `les`, `light`, `miner`, `node` and `consensus` are as in 1.10.26 apart from the generic `prque`.** No rule of any chain and no database format changes; the flags are the same except the new `--log.file`; `dumpconfig` values are the same; a data directory goes old -> new -> old -> new.

Read `docs/runbooks/geth-sync.md` ("Where the sync stands"): the later releases (1.12 to 1.17) are built on the parts not taken here.

## What changes

- **Go language level 1.18** (`go.mod`, `build/regression.mod` already had a later one), the vendored go-ethereum is 1.11.0, and `golang-set/v2` and `golang.org/x/exp/constraints` are vendored. `common/prque` and `common/lru` are generic there, so every user of `prque` in go-smilo is changed (`core/blockchain.go`, `core/tx_pool.go`, `trie/sync.go`, the downloaders of `eth` and `les`, the block fetcher, the old LES pools, `les/flowcontrol`, `les/servingqueue.go`).
- **`accounts/abi`:** integer decoding rejects values which do not fit the type (`unpack.go`, #26568).
- **`p2p`:** the discv5 packet changes (`v5wire`, the test framework of `cmd/devp2p/internal/v5test`), dnsdisc with `common/lru`.
- **`rpc`:** the ipc endpoint length check counts the terminating null (`ipc_unix.go`), client options and context headers, `DecimalOrHex` is gone (`FeeHistory` takes `math.HexOrDecimal64`).
- **Smaller:** `signer` and `graphql` (the test node has HTTP timeouts), `ethdb/leveldb` metrics (`manualMemAllocGauge`), the freezer (`freezer.go`, `freezer_table.go`), the skeleton (`skeleton.go`), the low disk space message, the base fee wiggle of the bind transactor, `--log.file`.

## Not taken, with the reason

- **The transaction pool package** (`core/txpool`): ours is `core/tx_pool.go` with SmiloPay and the private transactions.
- **Shanghai and the Merge:** `Header.WithdrawalsHash`, `types.Withdrawals`, `Prepare(rules, ...)` of the state with a timestamp, the opcode set (`PUSH0`, `PREVRANDAO`, EIP-3651, 3860, 1153), `consensus/beacon`, `eth/catalyst`, the JWT auth and `--authrpc` of `node`, the deprecation of the `personal` namespace.
- **The preparation of the path-based trie storage** (#26603 and the commits around it): `trie.New(id, db)`, `OpenStorageTrie(stateRoot, ...)`, the `rawdb` accessors with a scheme, `core.NewBlockChain(db, cache, genesis, overrides, ...)`, `trie/nodeset.go`, `trie/stacktrie.go`, `core/state/pruner`, the snapshot generator.
- **`eth/68`**, the `pebble` backend (`db.engine`), `internal/version` (ours keeps the linker flags `gitCommit` and `gitDate`), `fsnotify` for the keystore, the removal of `puppeth`, `mobile` and the Java and Objective-C bindings, the filter system changes (#25199 and the atomic pointer), the tracer interface changes (`CaptureEnd` without the time), `params/config.go` as before.

## Fixed here, found while merging

- The generic `prque` no longer ignores a negative index in `Remove` (the old one returned nil); the old LES pools of go-smilo (`clientpool.go`, `freeclient.go`) removed clients with index -1 after a `MultiPop`: `TestClientPoolL10C100Free` and `TestFreeClientPoolL10C100` panicked with a nil dereference. They check the index now.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package.
- Unit tests of every package except `consensus/test` (results below), `make test-e2e`, and a network of `v1.10.26.0` and this binary together (every second node old).
- Old and new binary compared: all flags of the old `--help` exist (new: `--log.file`), `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` has the same values, the config files load both ways, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- **This is not "go-smilo is on go-ethereum 1.11.0":** it is 1.10.26 plus the parts above. The release notes say so.
- The discv5 changes ran in the unit tests of upstream (`p2p/discover`), not between nodes of different releases.
