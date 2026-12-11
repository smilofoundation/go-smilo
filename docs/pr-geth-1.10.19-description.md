# Update go-smilo to go-ethereum 1.10.19

**TLDR:** go-ethereum 1.10.19 (53 commits, 193 files) on go-smilo: the `eth/67` protocol, the owner of a trie, the snapshot journal rework, and the Go language level 1.17. **It changes no rule of any chain and no database format beyond 1.10.17's: the state roots of the earlier releases still hold. Two things change at start-up: the node advertises `eth/67` too, and it exits when the database has receipts in the pre-1.9 freezer format (`--ignore-legacy-receipts` starts it anyway, `geth db freezer-migrate` converts them).** The Gray Glacier fork, the Ropsten changes and the engine API are not taken. To be tagged `v1.10.19.0`. Needs `v1.10.18.0` (pull request #152) merged first.

## What changes

- **`eth/67`** (`30602163d`): advertised with `eth/66` (and 65 for the engines of go-smilo, whose tables in `consensus/protocol.go` name every version: a version missing from a table panics the node at start). `eth/67` has no `GetNodeData` and `NodeData`; the other messages are the same. A node of the earlier releases speaks `eth/66` to this one.
- **The owner of a trie** (`22defa5af`, `6b3e6cb2a`): `trie.New(owner, root, db)` and `NewSecure`; the storage trie of an account has the account hash as its owner. The callers of ours in `les`, the snap handler and the tests are changed.
- **Snapshot journal rework** (`c375ee91e`, `a10660b7f`): the journal is loaded and checked in one pass, `geth snapshot check-dangling-storage` and `inspect-account` exist, `traverse-rawstate` takes more.
- **`geth` exits when the freezer has legacy receipts** (`0559a9a61`) and `--ignore-legacy-receipts`.
- **Smaller:** jump destination analysis is faster (`997f1c4f0`), the pending block and its receipts reach the log filters (`d9566e39b`, `03157b6ef`; the log filter of `eth_getLogs` for `pending` uses `PendingBlockAndReceipts`), `abigen` reads a combined JSON from stdin (`0287e1a7c`) and no longer repeats field names of a struct (`84b327244`), `rpc` has histograms for its timers (`106a162b7`), `debug_accountRange` takes its start as hex (`10da98072`), a clique race and a canonical hash marker are fixed (`884522730`, `f9806dc87`).
- **Go language level 1.17** in `go.mod` (it was 1.16, upstream's too): the 13 modules which `vendor/modules.txt` has as implicit are required explicitly in `go.mod` now, as Go 1.17 asks.

## Not taken, with the reason

- **Gray Glacier** (`d8f963811`, EIP-5133): a difficulty bomb delay of Ethereum's mainnet; go-smilo's `params/config.go` and the forkid tests stay as they were. The `Ropsten` terminal total difficulty changes (`7e9514b8c`, `be9742721`) are not ours either.
- **The engine API** (`b60a08d2f` removes its unauthenticated endpoint; `2227589f9`, `93fe17559`...), the JWT log line, `debug_traceCall` block overrides (go-smilo's tracing API is its own; `BlockOverrides` is in `internal/ethapi` and unused), the faster reorg of `core/blockchain.go` (`86af78879`: ours keeps its own `reorg`), the new String of the chain config (`41e75480d`), `golang.org/x/term` (`cmd/puppeth` keeps `x/crypto/ssh/terminal`), upstream's fuzzers and `les` changes.

## Fixed here, found while merging

- The new test of the name conflict of bindings signed with a chain id which our simulated backend does not know: it uses the legacy transactor as the other cases do.
- The snapshot generator tests of ours open their tries with the new owner argument (the rest of `generate_test.go` is ours, as the account of ours has SmiloPay).

- **`TestSkeletonSyncRetrievals` waits for its counters** (a separate commit, test file only; it was pull request #153 and is folded in here to save one run of `ci`): it failed in the run of `ci` on `master` after the merge of 1.10.17 and in 4 of 6 batches of 20 runs on a loaded machine (the counters of served headers and dropped peers were read before the last request of the cycle was counted); with the change 0 of 6 batches of 20 fail.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package (compile errors: none; the vet warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 124 packages pass and 56 have no test files; one failed, `TestGolangBindings` (the name conflict case of upstream signed with a chain id), and passes after the change above (33 of 33 tests of the package).
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.18.0` and this binary (every second node old).
- Old and new binary compared: the flags of `--help` are the same except `--ignore-legacy-receipts`, the config files load both ways, `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` has the same values, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- **`geth` exits on a database with legacy receipts:** go-smilo's `dbHasLegacyReceipts` ran in the tests of upstream, not on a go-smilo database made by an old release.
- `eth/67` between this and an older binary was run in the e2e networks of old and new binaries (every second node), where the old one speaks `eth/66`.
- The snapshot commands `check-dangling-storage` and `inspect-account` ran in no test of ours.
