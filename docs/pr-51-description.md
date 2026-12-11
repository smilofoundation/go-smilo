# Update go-smilo with Autonity 0.6.0 (#50)

**TLDR:** Tendermint now runs on the Autonity 0.6.0 contract. A real chain starts, produces blocks and processes public and blackbox private transactions. The build, tests and Docker images work on current Go.

## Consensus and chain fixes

- Chain start: the Autonity contract deploys with the default code size limit (system contract only).
- Chain start: `geth init` rejects a Tendermint genesis without `istanbulBlock: 0`, or with a contract user without an enode.
- Transactions: fixed so Tendermint chains mine them and charge execution gas.
- Contract support: added the `enodeCheck` precompile at `0xff`, on Tendermint chains only.
- Contract upgrade: the new contract now gets a committee, so validators no longer panic.
- Sync: the Tendermint protocol length is 19, so the sync request can be sent.
- Deadlocks and shutdown panics: fixed in block insertion, engine start/stop, commit and node stop.
- Private state: the miner now persists it.
- EIP-712: fixed number padding in the signer.
- Proof of work: `ethash` sealing never returned a mined block; miners and `Seal` used different channels.
- **Sport security fix:** a byzantine validator could stop the chain. `COMMIT` messages were counted without checking their committed seal, so a relabelled `PREPARE` put an empty seal into the block, which the other nodes then rejected. Commits for old blocks now also seal the right block.
- **Security:** Sport, SportDAO and Istanbul now reject a message not signed by the address it claims.
- **Security:** SportDAO and Istanbul now check the committed seal of a `COMMIT`, as Sport does.
- Gas: Istanbul and SportDAO chains with an Autonity contract now charge execution gas, not only the intrinsic gas.
- Transaction pool: chains with an Autonity contract now check SmiloPay, so a transaction which could never be mined is refused. Chains with `isGas` false accept transactions without a gas price instead of rejecting every one.
- Memory: a stopped node left its database freezer and miner goroutines running, holding about 9 MB.

## Build, Docker and tests

- Builds on current Go; the unlinkable `memsize` package is removed.
- New Dockerfiles for `geth` and blackbox, plus `make docker-images` and `make test-regression`.
- New `make test-e2e`: a four-validator Tendermint network with real `geth` and blackbox processes.
- New unit tests for the genesis checks, the precompile, gas charging and the protocol length.

## Behaviour changes to check before merging

- Tendermint genesis needs `istanbulBlock: 0` and an enode for **every** contract user, stakeholders included.
- Tendermint wire protocol changed, so old and new nodes should not be mixed.
- Private transactions need `gasPrice` 0, so the chain needs `minGasPrice` 0.
- A contract upgrade needs `custom_transaction_size_limit` 128 and about 60M gas or more.
- The `/memsize` debug endpoint is gone.
- Istanbul and SportDAO blocks produced before this PR don't replay to the same state, because execution gas is now charged.

## CI

Travis no longer reports on this repository. `.github/workflows/ci.yml` runs the unit tests, the consensus tests (one process per test, in parallel jobs) and the Docker regression specs on GitHub Actions. The job named `ci` is the one to require on `master` instead of `continuous-integration/travis-ci`.

## Still skipped

- Discovery v5: its forward compatibility vectors are in the v4 packet format, and the network simulations need Native Client, which Go dropped.
- JavaScript tracer: aborting inside a running step is not possible with duktape. Aborting between steps is tested.
- Android bindings test: needs the Android SDK and `gomobile`.
- Both `StarOverParticipant` topology tests: consensus messages only go to committee members, so validators connected through a participant alone never agree.
- `ethereum/tests` state and blockchain suites: go-smilo accounts also hold SmiloPay, so state roots never match.

## Test changes worth a look

- Re-enabled skipped tests, and fixed what they showed:
  - `TendermintMemoryLeak`: found the two memory leaks above. It now warms up caches and lets stopped nodes finish before counting.
  - `TendermintTC7`: passed 20 times out of 20, now repeats 3 times to save time.
  - 15 Tendermint topology and external-user tests: their nodes redial after 1s (new `p2p.Config.DialHistoryExpiration`, default still 35s), external users are left out of connectivity checks, and the final topology check can now fail.
  - `ChainIndexerWithChildren`: the test's reorg model was off by one on section boundaries.
  - `forkid`: expected IDs recomputed for go-smilo's genesis blocks and forks.
  - `puppeth`, DAO, LES transaction status, Istanbul and SportDAO block handling: stale expectations in the tests.
  - `ethash` `TestMode`, `TransactionDropping`, `PrepareAutonityContract` invalid enode.
- Star topology upgrade test re-centred to avoid a known peer pruning race.
- External-user tests run with node permissioning on.
- Regenerated the Autonity test bindings from the 0.6.0 ABI.
- The legacy "always accepts blocks" case now uses a real engine instead of an empty mock.
- The legacy start/stop tests wait 60 blocks for pending transactions, as the main suite does: a restarted node only mines once its sync is done.
- `TestBroadcastBlock` waits for peers to register before sending.

## Test results

All GitHub Actions jobs pass on `a06b0ddc`: unit, seven consensus groups, the Docker regression specs and the `ci` gate. The numbers below are from local runs.

- **Unit tests:** 86 packages, 2,387 tests, no failures, 19 skipped.
- **Tendermint consensus:** all pass except the two skipped `StarOverParticipant` tests.
- **Legacy consensus:** 12 of 12 pass.
- **Docker regression:** Sport 16 of 16, Smilo with blackbox 18 of 18.
- **Blackbox:** `TestPrivateTransactionBlackbox` with `-race` and the Tendermint end to end test pass.
- **Build:** `make eth` and `make docker-images` work, and `Dockerfile.alltools` builds.
- `go vet` still reports older findings, for example the struct tags in `cmn/graph`.

Two load-sensitive tests were fixed: the `CheckBlockWithSmallFee` hook now takes the next nonce when one is queued, and `HandleNewBlockMessage_whenTypical` (Sport, SportDAO, Istanbul) waits for the core.

Under heavy load `TestWalletNotifications` could also fail on the order of events; it no longer depends on it.

A third was fixed: `TestBoundedForkedSync63Fast` failed about one run in five on a loaded machine, because the downloader test chain lost track of headers it had moved to its ancient store. After the fix, 1,200 runs under the same load passed.

**`ethereum/tests` data:** the submodule is now registered where the tests look for it. After `git submodule update --init`, the keystore, `CalcDifficulty`, difficulty, RLP, transaction and VM tests run and pass; without it they skip.

## Regression suite

The specs live in the separate `go_smilo_regression` repository. The matching changes are in smilofoundation/go_smilo_regression#1, and the Docker specs only pass with them:

- blackbox 2.x configuration, `--allow-insecure-unlock`, newer client APIs and `miner_stop` without arguments
- new validators are funded in genesis, because Sport only accepts proposals for funded accounts
- the Sport (non-Smilo) specs never ran before: `BeforeEach` declared a local chain variable that hid the suite's one
- the private transaction specs wait for blocks before sending, as the nodes need some round changes before the first commit
