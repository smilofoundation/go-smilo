# Update go-smilo to Autonity 0.14.1

**TLDR:** Autonity 0.14.1 (5 upstream commits, 10 files) on top of 0.14.0: the aggregator stops keeping every height and round for ever, the gossip no longer waits for slow peers, and the channel of unverified messages is five times larger. **The diff changes nothing of what a node signs, hashes or verifies** (consensus rules, messages, state transition), so nodes of 0.14.0 and 0.14.1 should agree; that was read from the diff and not run. To be tagged `v1.10.16.8`. Needs 0.14.0 (`v1.10.16.7`) merged first.

## What changes

- **Aggregator cleanup** (`65bca9b5d`): a round which was processed leaves the aggregator's map, and on its tick the aggregator drops the heights the core has passed (it kept them for ever). Two gauges count the rounds and the heights it holds.
- **Gossip without a limit** (`acf8a3219`): the gossiper limited the sends in flight to 64, and a gossip to more peers than that waited for a slow one, so the core which called it waited too. Each peer is sent the message in its own goroutine.
- **Message channel** (`52f0578ac`): the channel of the unverified messages holds 5000 (1000 before), the p2p handlers post to it without a goroutine each, and the size cache of the known messages has 4999 buckets (499).
- **Metrics for spikes** (`a7b82c2cd`): the gauges are no-ops here (go-smilo has no `BufferedGauge`), as the other buffered gauges.
- **Not in 0.14.1, found while testing it: a shutdown panic of the consensus network (0.13.0's code).** `runConsensusPeer` added itself to the wait group of the ACN while `Stop` was waiting on it: the node panicked with `sync: WaitGroup is reused before previous Wait has returned` when it shut down. `v1.10.16.6` and `v1.10.16.7` have it. It showed once in 11 runs of a live test pinned to two busy cores. A stopped flag under a mutex is checked before the `Add` now (`TestPeerOfAStoppedNetworkIsRefused` fails without it; the stress test next to it needs `go test -race`).
- Version numbers (`a5d0ecda7`): `geth version` shows `1.10.16.8` and `Autonity Version: 0.14.1`.

## Not taken

Nothing of the five commits is left out except the instant metrics, which are no-ops (`BufferedGauge` again).

## Verified

Local, on the code of the branch (the merge of `master` after it adds nothing):

- Unit tests of every package except `consensus/test`: 118 packages pass; the faulty validator tests pass.
- `make test-e2e`: pass.
- The 25 live Tendermint tests, one process each: 24 passed and `TestACSystemOperatorOPs` failed once (`error while executing hook for validator index V1 and block 25, err execution reverted: Amount exceeds balance`). The six consensus groups of `ci` pass, and the test passes there (and in the earlier run of `ci` of this pull request).
- **`TestACSystemOperatorOPs` is flaky, and not only on this branch.** The hook of V1 at block 25 (a burn) fails in about 1 run in 50: `v1.10.16.6` failed 1 of 54 runs on a free machine with `exceeds block gas limit`, this branch failed 3 of about 100 (`Amount exceeds balance` twice, `exceeds block gas limit` once). In the `Amount exceeds balance` run which I could read, one of the three validators never started its consensus engine (it waited for a sync event which never came); I did not find why, and I do not know whether `v1.10.16.6` has that part. The cause of `exceeds block gas limit` is not found either (the transaction pool of V1 refused a transaction whose gas it thought larger than the block gas limit).
- The Docker specs run in the `regression` job of `ci`.
- New tests, each made to fail by breaking its change (the stress test of the ACN stop is seen failing only under `-race`): the aggregator drops the heights and rounds it processed (without the cleanup of the heights it fails), the gossip to 100 slow peers returns (with the limit of 64 put back it waits), 4000 unverified messages are posted without waiting (with a channel of 1000 it waits), and a gossip sends only to the peers which do not have the message.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`); 0.14.1 changes no contract.
- No network of 0.14.0 and 0.14.1 binaries together: that the two agree is read from the diff (nothing of what a node signs, hashes or verifies changed), not run.
- The unlimited gossip trades a bounded number of sends in flight for no bound: a slow peer now costs a goroutine per message until its send returns. Upstream took the limit out for this reason, and I did not measure what it costs under load.
