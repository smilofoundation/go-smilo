# Miner: subscribe to the sync events before the update goroutine runs

**TLDR:** a validator of a Tendermint chain could miss the one event which tells it to start its consensus engine, and then started it 35 seconds late. This is the cause of the flaky live tests `TestACSystemOperatorOPs` (and, as far as the log shows, `TestUpgradeMechanism`'s nil `transactor`). **It changes no consensus rule, no state transition and no format; it changes when a node which has its peers at start starts consensus: at once, as it was meant to.** To go into the next release.

## What was wrong

- The eth handler posts `downloader.SyncedEvent` once (`chainSyncer.postSyncedEvent`): the node has enough peers and none is ahead. The miner of a Tendermint chain (Autonity 0.13.0) starts the consensus engine only when it gets this event or `DoneEvent`.
- `miner.New` started `go miner.update()`, and `update` called `mux.Subscribe` as its first statement. A `TypeMux` drops an event which nobody is subscribed to: an event posted before the goroutine first ran was lost for good. The node then waited for the next sync, which the handler forces every 35 seconds.
- The miner test of 0.13.0 already says "an event posted before that is lost", and works around it in the test by posting again and again. Production code posts once.

## Evidence that this is the flake

All saved logs of `TestACSystemOperatorOPs` under load (2 cores, 2 busy loops), 38 runs:

- the 4 runs which failed (`Amount exceeds balance` or `exceeds block gas limit` at the hook of V1 at block 25): in each of them two validators log "Chain syncing completed, the consensus engine can start" within the first 5 seconds and the third one logs it 35 seconds later (after "Block synchronisation started");
- the 34 runs which passed: all three validators log it within the first 5 seconds.

The failure is the test's: the hooks of V0, V1 and V2 send transactions which depend on each other, and a validator which starts 35 seconds late is behind the hooks of the others. The same holds for a nil `transactor` in `TestUpgradeMechanism` (set by V0's hook at block 2, read by the hooks of V1 and V2): I no longer have that log, so for this test it is the same mechanism, not shown.

## What changes

- `miner.New` subscribes to the four downloader events and passes the subscription to `update`.
- `TestTendermintMinerSeesTheSyncEventPostedAtOnce`: 30 miners, each gets its sync event the moment it exists (`GOMAXPROCS(1)`, the worst case of a busy machine); each has to start its engine. Before the change 30 of 30 never started it; now all start.

## Verified with the change

- `TestACSystemOperatorOPs` under the same load as the 38 runs above (2 cores, 2 busy loops): **45 of 45 runs pass, and in 44 of them all three validators log "Chain syncing completed" within the first 5 seconds**. The 45th run passed too, and one validator logged it 35 seconds later: that validator logged "current peer count=1, required=3" at its start. I could not make this happen again: 150 runs of the first 14 seconds of the test (debug logging of `nextSyncOp` in a scratch copy), all 150 with three early starts, and 40 of 40 loaded runs of `TestAutoMiningForNewSelectedValidator`. So the change removes the dominant cause (4 of 38 runs had a late validator before; 1 of 45 after in the same test, and 0 of 150 in the short runs) and not every possible late start; the cause of the one late start is not known.
- With the change taken out, `TestTendermintMinerSeesTheSyncEventPostedAtOnce` fails (30 of 30 miners lost their event).

## Not verified
- `TestAutoMiningForNewSelectedValidator` (a joining node whose first chain segment came 70 seconds late) is another failure: it is about the downloader of a node which joins, not about the miner's event. Not changed here.
