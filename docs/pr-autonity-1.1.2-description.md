# Update go-smilo to Autonity 1.1.2

**TLDR:** Autonity 1.1.2 (2 upstream commits, 8 files) is Autonity's own mainnet: its genesis, bootnodes and start without a network id, plus a fix of the Makefile of the generated contracts. **go-smilo takes none of it, so this release changes the version numbers and adds one test, and nothing about what a node does.** To be tagged `v1.10.16.10`. Needs 1.1.1 (`v1.10.16.9`) merged first (it is).

## What is in Autonity 1.1.2 and what we do with it

- **Mainnet configuration** (`03bcaa30e`, 7 files: `params/mainnet_config.go`, `params/bootnodes.go`, `core/genesis.go`, `cmd/autonity/main.go`, `cmd/utils/flags.go`, `eth/backend.go`, `params/version.go`): the genesis of Autonity's mainnet with its allocations and schedules, its three bootnodes, a start with no network id which becomes that mainnet (before it exited), a node with no genesis writes it (before it was an error), a banner and some log lines. **Not taken.** Taking it would point a go-smilo node without a genesis at Autonity's bootnodes and write Autonity's genesis. go-smilo's `params.MainnetBootnodes` stays empty and a node with no genesis still writes `DefaultGenesisBlock`.
- **Makefile** (`e356a38dd`): the generated Go files of the contracts get one import block (`gen-contract`). Not applicable: go-smilo has no such target (its bindings come from `abigen`).
- The log lines in `eth/backend.go` (genesis time format, "MAINNET GENESIS VALIDATOR", the less frequent countdown) are in `genesisCountdown` and the validator banner, code which go-smilo did not take in 0.14.0.

Checked in the tree before saying so: no Bakerloo, Piccadilly node or mainnet config in `params` or `core/genesis.go` (`cmd/picgen` is Autonity's generator of the Piccadilly allocations, which came with the 1.1.1 replay, and 1.1.2 does not touch it), `MainnetBootnodes` is empty, no `genesisCountdown` and no `gen-contract` in `eth/backend.go` and the Makefile.

## What changes

- `geth version` shows `1.10.16.10` and `Autonity Version: 1.1.2` (`params/version.go`, `CLAUDE.md` lists the tag).
- New test `TestVersionNumbersAreTheLastRelease` (`params`): it reads the last release line of `CLAUDE.md` and compares the tag number and the Autonity version with `params/version.go`. A release which moves one and not the other, or forgets the list, fails it (checked: with either number put back the test fails with a message naming both).
- `docs/upgrade-gotchas.md` has a section for 1.1.2.

**It changes no consensus rule, no state transition and no format**: nodes of `v1.10.16.9` and `v1.10.16.10` run the same code.

## Verified

- `go build ./...` and `go vet ./params/` pass; the unit tests of `params` (31) and `cmd/geth` pass; the new test passes and fails when the tag number or the Autonity number is put back (both tried).
- The unit, live and Docker tests run in the `ci` check of this pull request. I did not run them locally: the diff is two numbers, one test and documents.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`); 1.1.2 changes no contract.
- No network of `v1.10.16.9` and `v1.10.16.10` binaries together (the code is the same, read from the diff).
