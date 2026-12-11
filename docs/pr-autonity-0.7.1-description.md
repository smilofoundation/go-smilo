# Update go-smilo to Autonity 0.7.1

**TLDR:** the one change of Autonity 0.7.1 which applies here, plus project documentation and Docker specs for Tendermint. To be tagged `v1.9.7.4`.

## Autonity 0.7.1

- Network economic metrics: the node now checks what the contract returns and reports what is wrong (autonity commit 03a0d20). The marshalling bug this commit fixes was already fixed here with 0.7.0.
- Upstream stops the node with a panic when the metrics can't be read. Here the node logs the error, as a contract upgrade can change what the contract returns.

## Left out

- CVE-2020-28362: upstream builds with Go 1.15.5. Our Dockerfiles use Go 1.25 and CI uses 1.26 already.
- Node console, README and upstream workflow changes: we don't have these.

## A Tendermint deadlock, found by CI

- `TestTendermintStartStopFNodes` hung for 40 minutes on `master` after #92: a node's `core.Stop` never returned.
- Cause found in the code: a proposer waiting for a block which is stopped (the miner does that around a sync) keeps counting as waiting. The next block is sent to nobody with the mutex held.
- Fixed in `tendermint/core/unmined_block.go`. Two tests hang without the fix.
- Inherited from Autonity, and present in our releases before this one.
- The CI log did not keep the other stacks, so this is the most likely cause of that hang, not a proven one. The test script now prints them on a timeout.

## Also

- `CLAUDE.md` with the version rule, and runbooks for porting an Autonity release and for syncing with go-ethereum.
- `.github/scripts/replay-upstream.py`, which ports an upstream commit with three-way merges.
- `make test-regression` runs new Tendermint specs. Until now the Docker specs only ran Sport. They need the branch of the same name in `go_smilo_regression`.
- `SmiloMinorPatch` is set to the number of the release tag, so `geth version` shows `1.9.7.4`.
- The regression branch also fixes two Docker specs which added validators before the chain had started. One of them failed that way on `master` after #11.
- Before the merge: smilofoundation/go_smilo_regression#2.
