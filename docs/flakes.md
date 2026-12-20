# Test flakes: log

**TLDR:** every test which failed in a sweep and passed alone, with its cause, the numbers that proved it, and the fix. A new flake goes here, not in `CLAUDE.md`. Read it before you rerun a failing test: a flake which reproduces under load has a cause, and most of the ones below were found that way.

## Method

- A flake which reproduces under load has a cause: find it, do not rerun it.
- Build the test binary, then run it next to busy loops, in the directory of the package:

```
go test -c -o /tmp/pkg.test ./src/blockchain/smilobft/<package>
cd src/blockchain/smilobft/<package>
for i in $(seq $((2 * $(nproc)))); do sh -c 'while :; do :; done' & done
/tmp/pkg.test -test.count=100 -test.run '<Test>'
kill the loops by their PID when done (no pkill with a pattern)
```

- Two busy loops per core is the start. If it does not reproduce, six per core did (`TestEth2PrepareAndGetPayload`, `TestThrottling66Full`), and `GOMAXPROCS=2` with `-test.parallel=64` on the whole package did (`TestFakedSyncProgress66Full`, the `rpc` tests).
- Run the whole package, not only the test: some need the other tests to compete for the CPU.
- A diagnostic `t.Logf` of the suspect value, or the goroutine dump of a run which hit the binary timeout, proves a cause faster than reading code.
- A raised timer which takes the failures to zero proves a timer cause. Raise only the one constant you suspect.
- Heavy loops on the whole machine make unrelated tests fail first, and other jobs change the result. To slow one test by a known factor, pin it and the loops to one core: `taskset -c 0`.
- If a test fails in your sweep and is not here: run it alone three times, then reproduce it under load. If it passes alone and you cannot reproduce it, say so in the pull request.

## Still unexplained

Seen once or twice in a sweep, never reproduced. Do not retry them blindly. If one fails in your sweep, run it alone three times and say in the pull request that it is a known one.

- `rpc` `TestClientCancelWebsocket`: "connection reset by peer" in the dial of the test helper (`httpTestClient` panics). The fault injection of the test only starts after the dial.
  - Tried, no failure: 200 runs alone, 28 package runs next to six busy loops per core, 10 package runs with `GOMAXPROCS=2` and 64 parallel tests, 360 runs as 24 concurrent processes next to 48 busy loops.
- `eth/catalyst` `TestEth2NewBlock`: "invalid number of transactions, have 0 want 1", once, at a load average of 25. Same symptom as the fixed `TestEth2PrepareAndGetPayload`, but its pool add is synchronous, so that cause does not apply.
  - Tried, no failure: 60 package runs next to six busy loops per core, 40 package runs with `GOMAXPROCS=2` and 64 parallel tests.
- `consensus/e2e` `TestZBFTLivenessAndSafety`: the network stayed at block 0 once in a full ZBFT end to end run (2026-12-13, 90 seconds, with the ACN transport, which is gone since `v1.17.11.12`). Passed 2 of 2 alone.
  - Tried, no failure: 8 runs one after the other next to two busy loops per core (16 cores, 32 loops), 61 to 82 seconds each, on the engine transport.
- `consensus/zbft/backend` package run: killed at 33 minutes once in a sweep under load (2026-12-13). The package takes 376 seconds alone: `TestVerifyHeaders`, `TestVerifyErrorHeaders` and `TestVerifyHeadersAbortValidation` build 100 blocks each at one block a second (about 100 seconds each, by design), so a sweep which loads the machine multiplies a long run.
  - Tried, no failure: 2 runs of the whole package next to two busy loops per core, 7.8 minutes each (`TestUnhandledMsgs` goes from 9 to 70 seconds under that load, the three above stay at 104).
- `whisper/whisperv6` `TestSimulation`: "Test was not complete (1 round): timeout 50 seconds", once in the sweep of the ZBFT completion (2026-12-13), while another test run used the machine. Passed 3 of 3 alone (24 to 28 seconds). A fixed 50 second budget on a loaded host is the likely cause, not reproduced under load.

## Seen and left alone

- `rpc` `TestClientNotificationStorm`: its own 10 second budget for 8000 calls. It fails every run under the extreme `GOMAXPROCS=2` stress and has never failed in a real sweep.
- `rpc` `TestClientBatchRequest_len`: failed once, not reproduced.
- `eth/downloader` `testFakedSyncProgress`: the same final head assumption as the fixed `les/downloader` test, but it never failed, so it was not changed without a traced failure.

## Explained and fixed

Numbers are failures per runs under load, before and after the fix.

### Timers too short for a loaded machine

- `consensus/e2e` `TestZBFTBeaconFinesTheMemberWhichDoesNotReveal`: 70 blocks of a chain with one of four validators stopped under the 90 seconds of `waitForBlock` (a block of the stopped validator loses a round, so the chain makes about 0.8 blocks a second). It reached block 69 at the deadline with a load average of 48 (other jobs on the machine), after 98 seconds in the run before. The test waits 240 seconds now (`waitForBlockWithin`). 1 in 2 under that load, then 0 in 3 (108 to 112 seconds each, load 25 to 40).
- `eth` `TestTransactionPropagation68`: the sink got 1 second to receive its first transactions. 9 in 100, then 0. The wait is a minute (#193).
- `consensus/tendermint/backend` `TestVerifyHeaders` and `TestVerifyErrorHeaders`: 100 headers verified under one timer of 2 seconds. 342 ms alone, over 2 s under load. 4 in 6, then 0 in 12. The timer is a minute in these two. `TestVerifyHeadersAbortValidation` keeps its short timer: there the timer expiring is the normal exit (#193).
- `cmd/geth` `TestWSAttachWelcome` and the IPC and HTTP attach tests: 3 seconds for a new geth process to open its endpoint ("did not open within 3s"). 1 in 60, then 0 in 180 (#194).
- `les/downloader` `TestThrottling66Full` and `TestThrottling66Fast`: 3 seconds to fill the block cache ("block count mismatch: have 0, want 1024"). 12 of 24 runs next to six busy loops per core, then 0; 12 of 12 package runs pass (#197).
- `TestBeaconForkedSyncProgress68Full`: a fixed wait of 3 seconds in the test.
- `eth/downloader` `TestThrottling68Full`: 3 seconds to fill the block cache ("block count mismatch: have 0, want 1024"), the same as in `les/downloader` above. A run which fails it does not end: the cleanup of the test waits for the sync which is blocked. Test and 8 busy loops pinned to one core (`taskset -c 0`): "have 5, want 1024" and killed after 8 minutes before, passed in 4.2 s after. The wait ends when the cache is full, and after a minute at the latest.
- `eth/downloader` `TestSkeletonSyncRetrievals`: 1.26 seconds (sleeps doubling from 20 ms) for the sync to fetch 10000 headers ("subchain 0 tail mismatch: have 3343, want 1", the sync still on its way down). Found in a whole package run next to six busy loops per core. The test alone, `GOMAXPROCS=2`, 96 loops on 16 cores: 20 of 20 failed, then 0 of 20. It waits up to 30 seconds, looking every 10 ms.

### Races in the test itself

- `consensus/test` `TestACSystemOperatorOPs` (the live consensus tests of the receipts change, 2026-12-19: "error while executing hook for validator index V1 and block 25, err nonce too low"): V1 had no peer until 34 s after its start and then imported 25 blocks at once, with the 7 transactions of the operator in blocks 7 and 8. The hook of block 25 took the nonce from the pool, which was still at the old head.
  - The stale nonce has two ends: "nonce too low" when the pool catches up between the read and the send, and, when it catches up later, a transaction which is taken and then dropped (the balance assert then reads 100 where it wants 50).
  - Forced: V1 refused peers for its first 10 s (a probe in `p2p`), the test on four cores next to 8 busy loops. 3 of 7 failed, then 0 of 30. Without the probe it did not come back: 40 runs alone, 40 under load.
  - Fixed: the test helper takes the higher of the pool's nonce and the chain head's (`nextNonce`).
  - Why V1 had no peer: the log of the run does not say why its first connections closed, and the dialer waits 35 s before it dials again. Every node learns its peers from the committee at the same moment, so each pair dials each other at once; on plain devp2p, 5 of 300 such cross dials ended with no connection on either side. That is the likely reason, not a proven one, and it is how go-ethereum's dialer behaves.
- `accounts/abi/bind` `TestGolangBindings`: the generated Overload test subscribed to its events in a goroutine, after the transaction could already be committed. A race, not a timer. 1 in 40, then 0 in 100. The subscription now happens in the main goroutine before the call (#194).
- `eth/catalyst` `TestEth2PrepareAndGetPayload`: the transaction was added with `sync=false`, so the pool might not have promoted it when the payload was built ("invalid number of transactions 0 != 1"). 5 in 300, then 0 in 300. The add is synchronous now (#195).
- `les/downloader` `TestFakedSyncProgress66Full`: the failed attacker sync can import block 1004, which is valid, before it is cancelled, so the head is above the tip of the valid chain ("final progress mismatch: CurrentBlock 1004, want 1003"). A diagnostic print showed `afterFailedSync.CurrentBlock=1004`. 2 in 30 package runs with `GOMAXPROCS=2`, 64 parallel tests and six busy loops per core. After the fix 14 clean runs before the binary timeout of my own; the proven mechanism is the evidence (#198).
- `core/txpool/legacypool` `TestTransactionPoolUnderpricingDynamicFee`: the test shim did not wait for the reorganization of the pool.
- `les` `TestLightServerDropsAClientWithBadProofs` (a test of round 29, found by the unit job of its own pull request): "the test peer is not connected". `newServerEnv` returns before the handshake has registered the peer in `pm.peers`, and the test checked at once. 53 failures in 60 runs next to two busy loops per core, 0 in 60 after the test waits (up to 5 seconds) for the registration, with `-race` and the same load.
- `consensus/e2e` `TestZBFTStageBByzantineKeyLive` (found by the `e2e-stageb` job of the pull request of round 31; it passed in the CI of the five pull requests before): "timed out waiting for a report which reverts is in a block: 1 reports until block 212, none reverted yet". The test expected a report which reverts, but each node sends the evidence of a key once and not at all when the key is guilty on the chain (`backend/evidence_send.go`), so a second report is only mined when another node's loop (a tick of 2 seconds) sends before the first report is in a block: a matter of timing, and none of the code of the round changed it. The fix: the test makes the second report itself (the data of the first one, from an account of the test, mined with status 0), and it no longer asks that the faulty node's own report is mined. Passed 3 of 3 alone after the fix.
- `les` `TestTransactionStatusLes2`: waited for the "underpriced" text (fixed in 1.15.9).
- `ethclient` `TestSendTransactionSyncTimeout` (and "expected a pending transaction" in the same test): the setup synced the pool before it imported the test chain, and the pool resets to the new head on its own goroutine, so a test which asked for the pending nonce at once got the nonce of the genesis state and its transaction was "nonce too low" after a millisecond, instead of the timeout of 200 ms which it waits for. Found in a sweep of the HotStuff branch (once), the same on master. 7 failures in 240 runs and 5 in 240 as 16 concurrent processes with `GOMAXPROCS=2`; a diagnostic print of the error showed "nonce too low". `newTestBackend` syncs the pool after the import: 0 in 240.

- `consensus/monadbft` `TestHappyPath` (4, 5 and 7 validators): "timeout: 20 blocks", once in the unit job of CI on a pull request which changed only markdown (2026-12-15). Alone it takes 0.2 s a network. The test network has no block period (blocks as fast as the CPU allows) and no downloader, a quorum is enough, so next to a loaded CPU one validator fell tens of blocks behind and the core did not close the gap: it is made for a gap of a few blocks (`SyncSlack` 3), walks the parents back, keeps nothing, asks them again forward, one block for each trigger and one request for a hash in 500 ms. A diagnostic dump at the timeout showed it every time: the other validators at head 46 to 257, one at 5 to 17 and the leader of the stuck view, `wanted` 20 to 128. The test needs all hosts at 20. Fix: the harness does not let a host make a block more than 3 above the slowest host (`hub.lagCap`, set by this test), the block period which the test lacks. 3 in 60 runs next to two busy loops per core before; a cap of 32 was not enough (8 in 150); a cap of 3: 0 in 150, and 0 in 8 runs of the whole package. The engine is not changed: a node far behind is the work of the eth downloader.

### Production causes

- `TestTendermintOneMalicious` (issue 184): the block builder of the miner ran after the stop of the chain. The cause is in the issue and its fix.
- `eth/downloader` `TestMissingHeaderAttack68Light` and `testFailedSyncProgress`: a header chain cache bug, the caches were filled before the batch was written.
- `eth/downloader`, "peer is stalling" from a peer which delivered everything: `TestMultiSynchronisation68Snap` (the unit job of CI on a pull request which changed only markdown, 2026-12-12), `TestBoundedForkedSync68Snap` (a sweep, 2026-12-20, after 1 second) and `testFailedSyncProgress` (once next to two busy loops per core, `GOMAXPROCS=2` and 64 parallel tests; the trace does not show the sync mode). A snap sync imports the blocks above the pivot while the last headers still come in, and each import sets the head header to its block. When a block below the tip was imported after the last headers were written, the check at the end of the header download read a head header below the difficulty the peer had promised, and the peer was dropped. `TestSnapSyncEndsWhileBlocksAreImported` forces that order: it failed 10 of 10, and passed 30 of 30 after the check counts the last canonical header which the sync wrote. The order was not caught in the three failures themselves. The message is also what a sync says when a header request fails and the goroutine which reports it is delayed (shown with a 50 ms sleep), but a request has 60 seconds in these tests.
- `rpc` `TestWebsocketLargeRead` and `TestClientWebsocketLargeMessage`: the server writes a message of 32 MB with a write deadline of 10 seconds (`defaultWriteTimeout`), ignores the failed write (`handler.go:307`), and the client waits until the websocket ping closes the connection ("close 1006 (abnormal closure)").
  - 8 of 10 package runs failed with `GOMAXPROCS=2`, 64 parallel tests and six busy loops per core. Raising only the write deadline took it to 0 of 8.
  - First reading was "the ping is the cause"; the durations showed the ping only ends the wait.
  - `defaultWriteTimeout` is a variable only for the tests, which set a minute. Production keeps 10 seconds (#199).
  - Open: the server still ignores a failed answer write, so a client can hang until the ping. Closing the connection there is a separate production change.

- `consensus/e2e` `TestZBFTOracle` (CI of the pull request of `v1.17.11.18`, 2026-12-14: "timed out waiting for the settlement of the term 0 (block 140): at block 90"): the chain stopped at the first block of the term 1 (height 91) and every node refused every proposal as "unauthorized", for 40 rounds. The cause is in the engine, from the round of the term keys: the miner builds and signs the block of height 91 as soon as block 90 is imported (`Seal` calls `AddSeal` with the key the node has at that moment), and the core takes the keys of the new term only when it starts the height 91 (`RotateKeys`). When the signing came first, the block was signed with the key of the term 0, which is not in the committee of the term 1; the candidate block of a height is proposed again in every round, so no round could end. The logs kept by the test (`/tmp/tm*/n*/geth.log`) showed all four nodes on their term 1 keys and the same proposal hash in rounds 39 and 40.
  - 1 failure in 3 completed runs of the test next to two busy loops per core (load average 36 to 41), after the one in CI. After the fix 0 in 10 runs under the same load (3 minutes each). The seal key is the key of the term of the block (`sealKeyOf`), a unit test covers each side of the term boundary, and three mutants of it are killed.
  - It passed in a full local run of the 21 `TestZBFT*` tests and in the CI of the oracle pull request: the order of the two goroutines was decided by the machine.
- `consensus/test` `TestBusTopology` (the live consensus tests of round 18, 2026-12-16: the test ended after 0 seconds and its log stopped at `CRIT Error with Oracle Contract configuration err="it is an error to set only of oracle contract abi or bytecode"`; `log.Crit` ends the process): the five nodes of the test are built at the same moment (the log lines are within 1 ms) and share one genesis: `makeGenesis` builds it once with `OracleContractGenesis{VotePeriod: 2}` (no ABI, no bytecode) and each node's `Genesis.toBlock` calls `ChainConfig.SetDefaults` on it. `SetDefaults` wrote the fields of the oracle one after the other (`ABI`, then `Bytecode`), and a second call between the two writes read "only one is set". That check is the only place which makes this message.
  - Alone it passed 3 of 3 (8 s each); in the full run it failed once. The torn read itself was **not reproduced**: 300 runs of a 16 goroutine test next to 32 busy loops did not hit the window (it is a few nanoseconds wide). What is proved is the race: the race detector reports it on the unlocked code (`TestSetDefaultsOfASharedConfigIsSafe`), and the message can come from nowhere else.
  - Fixed: `SetDefaults` takes a package mutex (`setDefaultsMu`) and `setDefaults` returns the error, so the test can check it. It does not change what a genesis gets. CI runs `TestSetDefaultsOfASharedConfigIsSafe` with `-race` (the torn read is invisible without it).
  - The same bug was in `AutonityContractGenesis.Prepare` (the ABI, then the bytecode; "it is an error to set only of autonity contract abi or bytecode"). No test shares an unprepared genesis, so it was latent. It reproduces without the race detector (`TestPrepareOfASharedAutonityGenesisIsSafe` fails in round 0 without the lock): `prepareMu` fixes it.
- `core` `TestChainIndexerWithChildren` (CI of the pull request of `v1.17.11.27`, 2026-12-19: "Canonical section count mismatch: have 501, want 502"): not load, the random section sizes of the test. After a reorg a chain indexer told its child that block `known * sectionSize` was unchanged, one past the last block of its valid sections, so a child with a section ending there kept a section of the old fork and was behind when the block was replaced. It failed every time with sections of 1 and 1 (3 of 3). Fixed (the child is told of `known * sectionSize - 1`; the test expected the same wrong block); `TestChainIndexerChildAfterReorg` has sizes of 167 and 251, which fail on the old code. In a node only the light client and server have a child indexer (the bloom trie after the bloom bits). go-ethereum has the same line.

### Not a hang

- `eth` `TestGraphDiamter`: builds a 1000 node network. 200 seconds alone, 320 for the package, 980 under load. Give the sweep `-timeout 30m`.

### The Docker regression harness

- Specs which fail in a `BeforeEach` with "Bind for 0.0.0.0:<port> failed: port is already allocated": the host port was taken between the moment the harness chose it and the bind of docker. The harness (separate repository, `container/ports.go` and `Start`) now picks a free port under a lock, and on a collision removes the container, takes other ports and starts again, up to 5 times, with the warning "A host port was taken before docker could bind it". Proved against real Docker: `TestStartTakesAnotherPortWhenTheHostPortIsTaken` passes with the retry and fails with one attempt (go_smilo_regression #14, go-smilo #196).
- Specs of the engines which fail in a `BeforeEach` with "<engine>-1 has not 3 peers after 1m0s", again and again on one machine and never in CI: the harness gave the test network a subnet outside the private ranges. It counted up from `172.18.0.0/16`, and on a machine whose docker networks hold everything up to `172.31` the next one is `172.32`, a public range. A node takes one inbound connection of a public address in 30 seconds, and there the containers saw each other through one address (the gateway), so the dials of the second node were closed at once (`Failed RLPx handshake ... err=EOF` at `--verbosity 5`). The harness now stays in private ranges (`container/network.go`, `TryGetFreeSubnet`, with a test).
