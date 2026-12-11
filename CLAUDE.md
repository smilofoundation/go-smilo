# go-smilo

**TLDR:** a go-ethereum node (on a Quorum base) with Autonity's Tendermint consensus and Smilo's own engines. go-smilo follows two upstreams, go-ethereum and Autonity. The node itself is on go-ethereum 1.17.11 (2026-12); Autonity is ported up to 1.1.2.

## Versions and tags

**TLDR:** the version follows the go-ethereum base, not the Autonity version. Tags, the numbers of `params/version.go` and the list of releases are in [Releases and tags](docs/releases.md). A release adds its line there, in its own commit: `params.TestVersionNumbersAreTheLastRelease` reads the last line and compares it with `params/version.go`.

## Layout

All node code is in `src/blockchain/smilobft/`. The module is `go-smilo` and dependencies are vendored. The build needs cgo and a C compiler (`crypto/blst`, vendored by `.github/scripts/vendor-blst.sh`).

- `consensus/acn`: the consensus network of Tendermint chains (Autonity 0.13.0), its own p2p server between the committee members; the other engines have none.
- Consensus engines in `consensus/`: `tendermint` (Autonity, with the fault detector in `tendermint/accountability` and the message router in `tendermint/router`), `sport`, `sportdao`, `istanbul`.
- `contracts/autonity_tendermint_<version>`: the system contracts of Tendermint chains (Autonity, Accountability, Oracle, ASM), their Go code and bindings; the bytecode and ABI are in `params/generated`.
- `contracts/autonity`: the older contract, used by the other BFT engines.
- `cmn/acdefault`: bytecode and ABI of the default Tendermint contract.
- Private transactions go through blackbox (`PRIVATE_CONFIG`).

## Tests

```
go test -timeout 30m $(go list ./src/blockchain/smilobft/... | grep -v '/consensus/test$')
go test -tags faulty ./src/blockchain/smilobft/consensus/sport/smilobftcore/   # byzantine validators
.github/scripts/consensus-tests.sh test '.'          # live Tendermint networks, hours
make test-e2e                                        # real geth and blackbox processes
make test-regression                                 # Docker specs
```

- Run the consensus tests through the script: each test needs its own process.
- **Requirement:** a pull request which ports go-ethereum, or changes the node (`core`, `eth`, `miner`, `consensus`, `trie`, `triedb`, the EVM), is only opened after the live consensus tests ran locally, on its head commit, through the script (the whole set `consensus-tests.sh test '.'`, or at least every group of the `consensus` matrix of `.github/workflows/ci.yml`: contract, topology, auto-mining, start-stop, byzantine-and-slow, base). `go test` of `consensus/test` times out, so never run it directly. The pull request says which tests ran and how they ended. CI runs the same tests on the pull request; the local run is what the notes of a release may claim for the commit, and it finds a failure before CI does.
- A batch of releases is verified on its head commit only: say so in the release notes, and do not claim that each commit alone passed the live tests.
- The Docker specs are a separate repository, cloned into `src/blockchain/regression`. Never add it to a go-smilo commit.
- A change which needs new specs needs a branch of the same name there. CI picks it up. Merge it no later than the go-smilo branch.
- A Docker spec which fails in a `BeforeEach` with "Bind for 0.0.0.0:<port> failed: port is already allocated" is not a node bug: the host port was taken between the moment the harness chose it and the bind of docker. The harness catches it (`container/ports.go`, `Start`: it removes the container, takes other ports and starts again, up to 5 times, and logs "A host port was taken before docker could bind it"). If the warning shows in a log, that is the retry working; if the spec still fails, look at the other error.
- Test traps:
  - The miner tests rewrite `miner/transactions.rlp`: `git checkout` it before a commit.
  - A new config key needs a line in `cmd/geth/testdata/config-keys.txt` (on purpose: `TestConfigKeys` refuses a config which the release before could not read).
  - `eth` `TestGraphDiamter` builds a 1000 node network and takes about 200 seconds alone (the `eth` package 320): the default timeout of 10 minutes of `go test` is too short when the sweep loads the machine, so always give the sweep `-timeout 30m` (CI has 20m, `make test` 30m). It is not a hang.
  - Still unexplained (seen once or twice in a sweep, never reproduced; do not retry them blindly, read what was tried):
    - `rpc` `TestClientCancelWebsocket`: "connection reset by peer" in the dial of the test helper (`httpTestClient` panics). The fault injection of the test only starts after the dial. No failure in: 200 runs alone and 28 package runs next to six busy loops per core, 10 package runs with `GOMAXPROCS=2` and 64 parallel tests, 360 runs as 24 concurrent processes next to 48 busy loops.
    - `eth/catalyst` `TestEth2NewBlock`: "invalid number of transactions, have 0 want 1" once, at a load average of 25. Same symptom as the fixed `TestEth2PrepareAndGetPayload`, but its pool add is synchronous. No failure in: 60 package runs next to six busy loops per core and 40 with `GOMAXPROCS=2` and 64 parallel tests.
    - If one fails in your sweep, run it alone three times, and say in the pull request that it is a known one.
  - Explained and fixed (the cause is in the commit or the issue): `TestTendermintOneMalicious` (issue 184: the block builder of the miner ran after the stop of the chain), `TestTransactionPoolUnderpricingDynamicFee` (the test shim did not wait for the reorganization of the pool), `eth/downloader` `TestMissingHeaderAttack68Light` and `testFailedSyncProgress` (a header chain cache bug: the caches were filled before the batch was written), `TestBeaconForkedSyncProgress68Full` (a fixed wait of 3 seconds in the test), `accounts/abi/bind` `TestGolangBindings` (the generated Overload test subscribed to its events in a goroutine, after the transaction could already be committed: 1 failure in 40 runs under load, a race, not a timer), `cmd/geth` `TestWSAttachWelcome` and the IPC and HTTP attach tests (3 seconds for a new geth process to open its endpoint: "did not open within 3s", 1 in 60 runs under load), `eth/catalyst` `TestEth2PrepareAndGetPayload` (the transaction was added without waiting for the pool and the payload was built at once: "invalid number of transactions 0 != 1", 5 in 300 runs under load, 0 in 300 after), `les/downloader` `TestThrottling66Full` and `TestThrottling66Fast` (3 seconds to fill the block cache: "block count mismatch: have 0, want 1024"; they failed in 12 of 24 runs next to six busy loops per core, 0 after), `les/downloader` `TestFakedSyncProgress66Full` (the failed attacker sync can import block 1004, which is valid, before it is cancelled: the head was above the tip of the valid chain, "final progress mismatch: CurrentBlock 1004, want 1003"; 2 failures in 30 package runs with GOMAXPROCS=2, 64 parallel tests and six busy loops per core), `rpc` `TestWebsocketLargeRead` and `TestClientWebsocketLargeMessage` (the server writes a message of 32 MB with a deadline of 10 seconds, ignores the failed write, and the client waits until the ping closes the connection: "close 1006 (abnormal closure)"; 8 of 10 package runs failed with `GOMAXPROCS=2`, 64 parallel tests and six busy loops per core, 0 of 8 after the tests took a minute), `eth` `TestGraphDiamter` (not a hang: 200 seconds alone, 980 under load: the timeout above), `eth` `TestTransactionPropagation68` (the sink got 1 second to receive its first transactions: 9 failures in 100 runs under load, 0 after the wait became a minute), `consensus/tendermint/backend` `TestVerifyHeaders` and `TestVerifyErrorHeaders` (100 headers verified under one timer of 2 seconds: 342 ms alone, over 2 s under load; 4 failures in 6 runs, 0 in 6 after the timer became a minute).
  - A flake which reproduces under load has a cause: find it, do not rerun it. Method: `go test -c`, then the binary with `-test.count=100` next to a busy loop (`sh -c 'while :; do :; done'`, two per core) in the directory of the package. If two per core does not reproduce it, six per core did (`TestEth2PrepareAndGetPayload`, `TestThrottling66Full`), and `GOMAXPROCS=2` with `-test.parallel=64` on the whole package did (`TestFakedSyncProgress66Full`). Run a whole package, not only the test: some need the other tests to compete.
  - The Go build cache grows to hundreds of GB: `go clean -cache` when `df -h /` shows under 40G free.

## Working rules

- Commits, pull requests and tags carry no AI attribution lines. The author of a commit is the person of the repository, never a placeholder name.
- `master` is protected, for admins too: the `ci` check must pass on a branch which is up to date with `master`. So merge one pull request at a time.
- Merge with merge commits.
- A change to consensus rules or state transition changes what old blocks replay to. Say so in the pull request.
- Nothing may change the hash or the RLP of the header or the state root of an existing chain without a fork gate: the golden tests `core/types/header_golden_test.go` and `genesis_golden_test.go` and `core/state/state_roots_test.go` must pass unchanged.
- Vendored dependencies: `go.mod`, `go.sum`, `vendor/modules.txt`, `build/regression.mod` and `build/regression.sum` change together. The regression build uses an older `golang.org/x/exp` (no `slices.SortFunc` with `cmp`: use `sort.Slice`) and the Go language version of `go.mod` (1.22: no range over functions, `slices.Collect`, `strings.SplitSeq`, `b.Loop`). Some vendored packages are older hand-maintained copies (`crypto/secp256k1`): check them when a go-ethereum release changes one.
- Never change the expected result of a test to make it pass without tracing the cause; say in the pull request why it differs.

## Porting go-ethereum or Autonity

- go-ethereum: [Port go-ethereum to the node](docs/runbooks/geth-node-port.md) has the rules and tools, what the tree has and does not have compared with upstream, how a batch is verified and how the release notes are written. [Sync with go-ethereum](docs/runbooks/geth-sync.md) is the plan.
- Autonity: [Port an Autonity release](docs/runbooks/autonity-release.md).
- [Upgrade gotchas](docs/upgrade-gotchas.md): read before any port, add to it after.
- The node speaks eth/68 and snap/1 only. Upstream go-ethereum dropped eth/68 in 1.17.1, so a go-smilo node does not peer with upstream geth 1.17.1 or later. go-smilo networks are made of go-smilo nodes; nodes built before eth/68 (up to `v1.10.26`) cannot connect either.
- On Sport, SportDAO and Istanbul validators peer over the eth p2p server, and the peer dropper (`eth/dropper.go`) can drop a peer which is not static or trusted: configure validators as static or trusted. Tendermint chains use the separate ACN server and are not affected.

## Fees

SmiloPay applies under every consensus engine. Read [Fees and SmiloPay](docs/fees.md) before changing anything about gas, fees or staking.
