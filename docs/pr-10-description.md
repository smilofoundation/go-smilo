# Byzantine test modes for Sport

**TLDR:** most of this branch is on `master` already. This adds the three attacks which were still missing.

## The old branch

- It added a faulty mode for Sport as a copy of the consensus core, and harness shims for the regression suite.
- The faulty mode and the byzantine specs (`SFS-05`, `TFS-05`) are on `master` since #51, as hooks in the real core which only the test build compiles. The shims are not needed any more.
- The branch was merged with `master`'s tree, so its history is kept and nothing old is applied.

## Added here

- `5` always propose: proposes also when another node is the speaker.
- `6` always round change: answers proposals and votes with a round change.
- `7` bad block: proposes a block whose body does not match its header. The old branch declared this one but never used it.
- A test which runs four validators in one process, one of them byzantine, for each of the three: `go test -tags faulty ./src/blockchain/smilobft/consensus/sport/smilobftcore/`. CI runs it.

Release builds are unchanged: the hooks are empty without `-tags faulty`.

The Docker specs still only use mode `1` (random), which does not pick the new modes: they assume that a faulty node never helps to reach a quorum.

## Noticed, not changed

`core.Stop()` stops the timers before the event handler has exited, so the handler can start a new round change timer which then outlives the engine. The race detector reports it in the always round change test. The code is the same in SportDAO and Istanbul.
