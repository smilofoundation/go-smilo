# Leave no round timer running when a consensus engine stops

**TLDR:** all four engines could raise a round change or timeout after they had stopped. Also upgrade gotchas and better runbooks.

## The bug

- Each engine stopped its timers first and waited for its event loop second. The loop starts timers while it works.
- Reproduced in Sport, SportDAO, Istanbul and Tendermint: one test per engine holds the loop busy while `Stop` runs, and then receives a timeout from the stopped engine.
- The `v1.9.7.4` notes named only the first three, from reading the code. Tendermint has it too.
- Fix: wait for the loop, then stop the timers.

## Sport only

- The handler was counted in its `WaitGroup` from inside its own goroutine. `Stop` right after `Start` returned before the handler had run.
- After the next `Start` two handlers ran on one engine.

## A test which hung CI

- `TestVerifyHeaders` of Istanbul hung the unit job for 20 minutes: it sends on the unbuffered abort channel, which blocks for good when verification has already finished. Not caused by this change.
- Sport and SportDAO had the same, Tendermint could fail from it. All four close the channel now, as `core` does, and still check that the verification stops.

## Documents

- `docs/upgrade-gotchas.md`: what went wrong or nearly did so far.
- The runbooks take go-ethereum one patch release at a time, and add the checks we learned.
