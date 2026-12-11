# Update go-smilo to Autonity 0.7.0

**TLDR:** Autonity's own changes from v0.6.0 to v0.7.0, plus two geth consensus fixes. The geth upgrade which v0.7.0 also contains (1.9.13 to 1.9.23) is **not** included.

## Ported, one commit per upstream PR

- Consensus: a proposal from the future no longer gets a nil prevote, and a proposal which already has a quorum of precommits is committed when it arrives (autonity PR 722).
- Consensus: out of range panic when resetting round messages (689).
- Contract: the v0.7.0 Autonity contract, compiled with solc 0.7.1 (699, 594). Users are added with `addUser`, stake is minted and burned, and there are no commission rates or bonding period.
- RPC: `tendermint_getCoreState` dumps the consensus state (688).
- RPC: the contract's view functions are exposed as `aut_*` methods on Tendermint chains (691).
- Node: `--genesis` initialises a node at start (692).
- Tests: member, stake and reward tests, a test of the `aut_*` methods, and hooks which return errors (594, 691, 673).

## Differences from upstream

- Economic metrics: upstream still expects the commission rates which the contract no longer returns, so it records nothing. Fixed here.
- `tendermint_getCoreState`: upstream waits forever when the engine is not running. Here it times out.
- `TestOldProposal` and `TestTendermintStartStopFPlusTwoNodes`: upstream skips them as flaky. They stay enabled.
- `geth init` and the default genesis block stay, next to `--genesis`.
- The miner race fix (725) does not apply: our miner has no such channel.
- Changes to the Node console, the Python e2e tests and upstream's workflows are left out, as go-smilo does not have them.
- The reward test counts the fees of every transaction a validator signed, which upstream's does not.

## Security

- CVE-2020-26241: the identity precompile returned its input, so a later memory write changed the return data.
- CVE-2020-26265: an account deleted earlier in the block handed its balance to the account created again at its address.

Both are fixed upstream in the geth version v0.7.0 is based on. Advisories fixed after geth 1.9.23 have not been checked against our code.

## Not included: the geth upgrade

go-smilo is based on geth 1.9.7. The upstream merge touches about 370 more files, and a trial three-way merge left about 440 conflicting hunks, with prerequisites from earlier geth releases missing. It needs its own project.

## Behaviour changes to check before merging

- A chain with a 0.6.0 contract can't be upgraded in place: the node calls `getState` and `getNewContract`.
- Blocks which relied on either CVE behaviour don't replay to the same state.
- The package `contracts/autonity_tendermint_060` is now `autonity_tendermint_070`.

## Test results

The GitHub Actions run on this PR covers the unit tests, seven consensus groups, the blackbox end to end test and the Docker regression specs.

`TestUnhandledMsgs` failed once on a loaded machine: it allowed one second for all messages. It now waits for them for up to ten.
