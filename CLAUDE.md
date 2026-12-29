# go-smilo

**TLDR:** a go-ethereum node (on a Quorum base) with Autonity's Tendermint consensus and Smilo's own engines. go-smilo follows two upstreams, go-ethereum and Autonity. The node itself is on go-ethereum 1.17.11 (2026-12); Autonity is ported up to 1.1.2.

## Versions and tags

**TLDR:** the version follows the go-ethereum base, not the Autonity version. Tags, the numbers of `params/version.go` and the list of releases are in [Releases and tags](docs/releases.md). A release adds its line there, in its own commit: `params.TestVersionNumbersAreTheLastRelease` reads the last line and compares it with `params/version.go`.

## Layout

All node code is in `src/blockchain/smilobft/`. The module is `go-smilo` and dependencies are vendored. The build needs cgo and a C compiler (`crypto/blst`, vendored by `.github/scripts/vendor-blst.sh`).

- `consensus/acn`: the consensus network of Tendermint chains (Autonity 0.13.0), its own p2p server between the committee members; the other engines have none.
- Consensus engines in `consensus/`: `tendermint` (Autonity, with the fault detector in `tendermint/accountability` and the message router in `tendermint/router`), `sport`, `sportdao`, `istanbul`, `qbft` ([QBFT](docs/qbft.md): validators in the header, no Autonity contract), `hotstuff` ([HotStuff](docs/hotstuff.md): the same header, votes to a leader), `raft` ([Raft](docs/raft.md): crash fault tolerant, NOT Byzantine, one operator; its own signed header), `jolteon` ([Jolteon](docs/jolteon.md): chained, the head is the block of the highest QC, side blocks, the engine owns the head), `chainedhotstuff` ([Chained HotStuff](docs/chainedhotstuff.md): Jolteon's parts with HotStuff's lock and 3-chain commit), `monadbft` ([MonadBFT](docs/monadbft.md): Jolteon's design with reproposals, NEC and speculative commit), `fasthotstuff` ([Fast-HotStuff](docs/fasthotstuff.md): Jolteon with the first timeout to the next leader only and the AggQC), `zbft` ([ZBFT](docs/zbft.md): Tendermint with native staking, term keys, a drawn committee, a lottery of proposers, evidence, a beacon for the seed; engine-channel transport `zbft`), `ethash` with the genesis key `pow` ([Proof of work](docs/pow.md): real Ethash/Etchash, an Ethereum chain).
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
  - Flakes: [Test flakes: log](docs/flakes.md) has the method to reproduce one under load, the two which are still unexplained, and every one explained and fixed, with its cause. A flake which reproduces under load has a cause: find it, do not rerun it. If a test fails in your sweep, run it alone three times, read the log, and say in the pull request whether it is a known one. A new flake goes in the log, not here.
  - The end to end tests leave directories `/tmp/tm*` (and a killed run its `geth` processes): clean your own with `.github/scripts/clean-test-dirs.sh <list written before the run>` and stop your own processes by pid; see the done gate of the runbook.
  - The Go build cache grows to hundreds of GB: `go clean -cache` when `df -h /` shows under 40G free.

## Working rules

- **Done means done.** Run the [done gate](docs/runbooks/add-consensus-engine.md#the-done-gate-before-the-pull-request-is-opened-before-it-is-merged-before-the-tag-before-the-issue-is-closed) before every pull request, merge, tag and issue close: it lists the plan items, the tests, the text search for leftovers and the self-check. A pull request is merged, and a release is tagged, only when the work is complete: every item of the plan is built, every test passes (a test which is flaky or broken is fixed or its cause found, not noted), the docs and the limits are true. No merge "with the rest in a follow-up", no TODO list in the pull request, the release notes or the issue, no issue closed with items left. If an item cannot be done, it is not hidden in a ticket: the pull request is not merged until it is done or the owner has said, in this conversation, to cut it. A limit which is a real property of the design (a bias, a thing no test can prove) is written in the docs; an unfinished item is not a limit. When something is found after a merge, reopen the issue and finish it before anything else.
- **Never ask the owner what to do next.** The standing goal is the list of open issues (for consensus engines: the issues of the label `consensus-engine`, tracking issue #238). Pick the next one yourself: first anything left over from the last round, then the open issues in order, and start. Ask only for what you cannot get yourself (a paper behind a login, a key, a decision which changes the product), say what you did meanwhile, and go on with the next issue while you wait.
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
- The node speaks eth/69, eth/68 and snap/1, under the capability name `eth` for every engine since `v1.17.11.1`; eth/69 since `v1.17.11.2` (the version upstream go-ethereum speaks since 1.17.1). A genesis with `noSmiloPay` has no SmiloPay and the accounts of Ethereum, see [Fees and SmiloPay](docs/fees.md); it is what a chain shared with go-ethereum nodes needs. Nodes of releases before `v1.17.11.1` name the capability after their engine (`istanbul`, `tendermint`...) and cannot connect to newer ones; nodes built before eth/68 (up to `v1.10.26`) cannot connect either.
- A node refuses a genesis which names no consensus engine and has no `terminalTotalDifficulty`, or names more than one (`eth/engine_select.go`): before, such a node ran an engine which accepts every block. How an engine is added: [Add a consensus engine](docs/runbooks/add-consensus-engine.md).
- Sport, SportDAO, Istanbul, QBFT, HotStuff, Raft, Jolteon, chained HotStuff, MonadBFT, Fast-HotStuff and ZBFT (with `transport: engine`) send their consensus messages over a capability of their own next to `eth` (`eth/protocols/eth/engine_channel.go`). Their validators peer over the eth p2p server, and the peer dropper (`eth/dropper.go`) can drop a peer which is not static or trusted: configure validators as static or trusted. Tendermint chains use the separate ACN server and are not affected.

## Fees

SmiloPay applies under every consensus engine. Read [Fees and SmiloPay](docs/fees.md) before changing anything about gas, fees or staking.
