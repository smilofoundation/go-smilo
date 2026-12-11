# Discard future consensus messages which are too far ahead (Autonity PR #1091)

**TLDR:** a committee member could freeze a node's future-message buffer with a few messages: the buffer dropped its highest height by counting down one height at a time, so a message of height 2^40 made the next overflow walk 2^40 heights with the buffer locked. Autonity's open pull request #1091 (issue #1090) discards messages beyond the end of the next epoch. This ports it, and fixes the walk itself. **It changes no consensus rule, no state transition and no format: a node discards messages it would have buffered for nothing, so it does not change what a chain does.** To be tagged `v1.10.16.11` (Autonity 1.1.2 plus this pull request).

## The problem, reproduced on `master` first

- `saveFutureMsg` keeps messages of heights above the core's. Over `maxFutureMsgs` (3000) it drops the highest height and then does `maxHeight--`, which leaves `maxHeight` at the dropped height minus one: a hole.
- With 2999 messages at close heights, one message of height 2^40 (it fits the buffer: nothing checks the height), and a message which overflows the buffer, the 2^40 message is dropped and `maxHeight` stays at 2^40-1. The next overflow counts down through the hole one height at a time, holding the lock of the buffer, which every consensus message from every peer needs. The test I wrote for it was still counting down 20 seconds later, with 2^40 steps to go (this is on `master`, before the change).
- Who can do it: a peer which sends consensus messages to the node (the committee).

## What changes

- **Autonity's #1091** (10 files, open on `develop`, with review comments from three people): a message up to `BootingTime / block period` heights ahead of the core is always kept (`params.BootingTime` is 2 minutes: the node can be that many blocks behind after a restart). A message further ahead is kept only up to the end of the next epoch (a validator which is in the committee of the next epoch cannot be in the one after it, because of the omission accountability), and `ErrTooFarInFuture` is returned for the others. The epoch info is read once per epoch.
- **Changes of ours to the pull request** (each one is in the tests):
  - the check is under the lock of the buffer: upstream writes the cached epoch info before it takes the lock, so two peers' goroutines race on it (found by running the new test with `-race` and moving the check out of the lock);
  - a failure to read the epoch info or the period is logged and the message is kept: upstream calls `log.Crit`, which stops the node;
  - a block period which is not set (0) does not divide by zero in `Start`;
  - the epoch period is read from the contracts config of the height (`EpochPeriodByHeight`), as the ACN does, not from the state;
  - **the walk is replaced by a search for the highest height left** (`maxHeight` is the real maximum after a drop), and an emptied buffer resets `minHeight` and `maxHeight`. Without it the length of the epoch decides how long the lock is held: a validator which is in the committee of the next epoch can still reach the end of it.
- Tests: `TestFutureHeightMessage` has the pull request's test (adapted: one prevote per height needs distinct hashes), and new subtests: the epoch limit and the boundary, the walk (the 2^40 message, with the epoch check turned off to test the buffer alone), a buffer filled with one height, the check from 8 goroutines (needs `-race`), the threshold for block periods 0 to 121. `newBlockChainWithConfig` is the test helper which changes the chain config.
- `params/node_params.go` has `BootingTime`. Version `1.10.16.11`, `CLAUDE.md` and `docs/upgrade-gotchas.md` (a section about upstream pull requests).

## Verified

Made to fail by breaking the change (each run on the tests of `TestFutureHeightMessage`):

- without the check of the epoch: the epoch test fails (expected 200 buffered heights, none);
- with the count down put back: the walk test fails after 10 seconds ("the future buffer is still looking for its highest height") and so does the buffer filled with one height;
- with the check outside the lock: `-race` reports the race in 2 of 3 runs of the 8 goroutines test (the detector is not deterministic).

Local, on the code of the branch: unit tests of `consensus/tendermint/...`, `params` and `eth` pass (16 packages); the future tests pass 3 of 3 under `-race`. The whole unit, live and Docker tests run in `ci`.

## Not taken, not verified

- The other open pull requests of Autonity which I read are not taken, and `docs/upgrade-gotchas.md` says why: #1167 (simultaneous dials: a draft whose tie-break can close both connections), #1030 (the write ahead log: ten open `todo` in it, no review, conflicts with the core of today) and #1137 (a go-ethereum sync, in review).
- The pull request is not merged upstream (it is open, and it conflicts with `develop`): I took its design and checked it against our tree and a reproduction, not against a release of Autonity.
- No live test sends a message beyond the epoch to a running network: the limit is tested at the buffer and handler level (`HandleMsg`), with the real chain and epoch info of a test chain.
- The limit uses the epoch period of the contracts config at the previous height: an epoch period changed by governance between the cache and a later message is read again only when the core passes the end of the epoch (as in the upstream pull request).
