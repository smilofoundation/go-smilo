# go-smilo

**TLDR:** a go-ethereum node (on a Quorum base) with Autonity's Tendermint consensus and Smilo's own engines. go-smilo follows two upstreams, go-ethereum and Autonity.

## Versions and tags

**TLDR:** the version follows the go-ethereum base, not the Autonity version.

- Tag format: `v<geth major>.<minor>.<patch>.<n>`, for example `v1.10.16.0`. `n` goes up with each release.
- A new go-ethereum base starts again at `.0`.
- Releases so far:
  - `v1.9.7.1`: Autonity 0.4.0
  - `v1.9.7.2`: Autonity 0.6.0 (this commit still reports Autonity 0.2.1)
  - `v1.9.7.3`: Autonity 0.7.0
  - `v1.9.7.4`: Autonity 0.7.1
  - `v1.10.16.1`: Autonity 0.10.1 (geth 1.10.16 itself is `v1.10.16.0`)
  - `v1.10.16.2`: Autonity 0.12.0
  - `v1.10.16.3`: Autonity 0.12.1
  - `v1.10.16.4`: Autonity 0.12.2 (Autonity's testnets only: no change of the node)
  - `v1.10.16.5`: Autonity 0.12.3
  - `v1.10.16.6`: Autonity 0.13.0
  - `v1.10.16.7`: Autonity 0.14.0
  - `v1.10.16.8`: Autonity 0.14.1
  - `v1.10.16.9`: Autonity 1.1.1
  - `v1.10.16.10`: Autonity 1.1.2 (mainnet configuration of Autonity only: no change of the node)
  - `v1.10.16.11`: Autonity 1.1.2 and the pull request #1091 of Autonity (future messages too far ahead are discarded)
  - `v1.10.17.0`: go-ethereum 1.10.17 (Autonity stays 1.1.2)
  - `v1.10.18.0`: go-ethereum 1.10.18 (Autonity stays 1.1.2)
  - `v1.10.19.0`: go-ethereum 1.10.19 (Autonity stays 1.1.2)
  - `v1.10.20.0`: go-ethereum 1.10.20 (Autonity stays 1.1.2)
  - `v1.10.21.0`: go-ethereum 1.10.21 (Autonity stays 1.1.2)
  - `v1.10.22.0`: go-ethereum 1.10.22 (Autonity stays 1.1.2)
  - `v1.10.23.0`: go-ethereum 1.10.23 (Autonity stays 1.1.2)
  - `v1.10.24.0`: go-ethereum 1.10.24 (Autonity stays 1.1.2)
  - `v1.10.25.0`: go-ethereum 1.10.25 (Autonity stays 1.1.2)
  - `v1.10.26.0`: go-ethereum 1.10.26 (Autonity stays 1.1.2)
  - `v1.11.0.0`: go-ethereum 1.11.0, the node itself (Autonity stays 1.1.2)
  - `v1.11.1.0`: go-ethereum 1.11.1, the node itself (Autonity stays 1.1.2)
  - `v1.11.2.0`: go-ethereum 1.11.2, the node itself (Autonity stays 1.1.2)
  - `v1.11.3.0`: go-ethereum 1.11.3, the node itself (Autonity stays 1.1.2)
  - `v1.11.4.0`: go-ethereum 1.11.4, the node itself (Autonity stays 1.1.2)
  - `v1.11.5.0`: go-ethereum 1.11.5, the node itself (Autonity stays 1.1.2)
  - `v1.11.6.0`: go-ethereum 1.11.6, the node itself (Autonity stays 1.1.2)
  - `v1.12.0.0`: go-ethereum 1.12.0, the node itself (Autonity stays 1.1.2)
  - `v1.12.1.0`: go-ethereum 1.12.1, the node itself (Autonity stays 1.1.2)
  - `v1.12.2.0`: go-ethereum 1.12.2, the node itself (Autonity stays 1.1.2)
  - `v1.13.0.0`: go-ethereum 1.13.0, the node itself (Autonity stays 1.1.2)
  - `v1.13.1.0`: go-ethereum 1.13.1, the node itself (Autonity stays 1.1.2)
  - `v1.13.2.0`: go-ethereum 1.13.2, the node itself (Autonity stays 1.1.2)
  - `v1.13.3.0`: go-ethereum 1.13.3, the node itself (Autonity stays 1.1.2)
  - `v1.13.4.0`: go-ethereum 1.13.4, the node itself (Autonity stays 1.1.2)
  - `v1.13.5.0`: go-ethereum 1.13.5, the node itself (Autonity stays 1.1.2)
  - `v1.13.6.0`: go-ethereum 1.13.6, the node itself (Autonity stays 1.1.2)
  - `v1.13.7.0`: go-ethereum 1.13.7, the node itself (Autonity stays 1.1.2)
  - `v1.13.8.0`: go-ethereum 1.13.8, the node itself (Autonity stays 1.1.2)
  - `v1.13.9.0`: go-ethereum 1.13.9, the node itself (Autonity stays 1.1.2)
  - `v1.13.10.0`: go-ethereum 1.13.10, the node itself (Autonity stays 1.1.2)
  - `v1.13.11.0`: go-ethereum 1.13.11, the node itself (Autonity stays 1.1.2)
  - `v1.13.12.0`: go-ethereum 1.13.12, the node itself (Autonity stays 1.1.2)
  - `v1.13.13.0`: go-ethereum 1.13.13, the node itself (Autonity stays 1.1.2)
  - `v1.13.14.0`: go-ethereum 1.13.14, the node itself (Autonity stays 1.1.2)
  - `v1.13.15.0`: go-ethereum 1.13.15, the node itself (Autonity stays 1.1.2)
  - `v1.14.0.0`: go-ethereum 1.14.0, the node itself (Autonity stays 1.1.2)
  - `v1.14.2.0`: go-ethereum 1.14.2, the node itself (Autonity stays 1.1.2)
  - `v1.14.3.0`: go-ethereum 1.14.3, the node itself (Autonity stays 1.1.2)
  - `v1.14.4.0`: go-ethereum 1.14.4, the node itself (Autonity stays 1.1.2)
  - `v1.14.5.0`: go-ethereum 1.14.5, the node itself (Autonity stays 1.1.2)
  - `v1.14.6.0`: go-ethereum 1.14.6, the node itself (Autonity stays 1.1.2)
  - `v1.14.7.0`: go-ethereum 1.14.7, the node itself (Autonity stays 1.1.2)
  - `v1.14.8.0`: go-ethereum 1.14.8, the node itself (Autonity stays 1.1.2)
  - `v1.14.9.0`: go-ethereum 1.14.9, the node itself (Autonity stays 1.1.2)
  - `v1.14.10.0`: go-ethereum 1.14.10, the node itself (Autonity stays 1.1.2)
  - `v1.14.11.0`: go-ethereum 1.14.11, the node itself (Autonity stays 1.1.2)
  - `v1.14.12.0`: go-ethereum 1.14.12, the node itself (Autonity stays 1.1.2)
  - `v1.14.13.0`: go-ethereum 1.14.13, the node itself (Autonity stays 1.1.2)
  - `v1.15.0.0`: go-ethereum 1.15.0, the node itself (Autonity stays 1.1.2)
  - `v1.15.1.0`: go-ethereum 1.15.1, the node itself (Autonity stays 1.1.2)
  - `v1.15.2.0`: go-ethereum 1.15.2, the node itself (Autonity stays 1.1.2)
  - `v1.15.3.0`: go-ethereum 1.15.3, the node itself (Autonity stays 1.1.2)
  - `v1.15.4.0`: go-ethereum 1.15.4, the node itself (Autonity stays 1.1.2)
  - `v1.15.5.0`: go-ethereum 1.15.5, the node itself (Autonity stays 1.1.2)
  - `v1.15.6.0`: go-ethereum 1.15.6, the node itself (Autonity stays 1.1.2)
  - `v1.15.7.0`: go-ethereum 1.15.7, the node itself (Autonity stays 1.1.2)
  - `v1.15.8.0`: go-ethereum 1.15.8, the node itself (Autonity stays 1.1.2)
  - `v1.15.9.0`: go-ethereum 1.15.9, the node itself (Autonity stays 1.1.2)
  - `v1.15.10.0`: go-ethereum 1.15.10, the node itself (Autonity stays 1.1.2)
  - `v1.15.11.0`: go-ethereum 1.15.11, the node itself (Autonity stays 1.1.2)
  - `v1.16.0.0`: go-ethereum 1.16.0, the node itself (Autonity stays 1.1.2)
  - `v1.16.1.0`: go-ethereum 1.16.1, the node itself (Autonity stays 1.1.2)
  - `v1.16.2.0`: go-ethereum 1.16.2, the node itself (Autonity stays 1.1.2)
  - `v1.16.3.0`: go-ethereum 1.16.3, the node itself (Autonity stays 1.1.2)
  - `v1.16.4.0`: go-ethereum 1.16.4, the node itself (Autonity stays 1.1.2)
  - `v1.16.5.0`: go-ethereum 1.16.5, the node itself (Autonity stays 1.1.2)
  - `v1.16.6.0`: go-ethereum 1.16.6, the node itself (Autonity stays 1.1.2)
  - `v1.16.7.0`: go-ethereum 1.16.7, the node itself (Autonity stays 1.1.2)
  - `v1.16.8.0`: go-ethereum 1.16.8, the node itself (Autonity stays 1.1.2)
  - `v1.16.9.0`: go-ethereum 1.16.9, the node itself (Autonity stays 1.1.2)
  - `v1.17.0.0`: go-ethereum 1.17.0, the node itself (Autonity stays 1.1.2)
  - `v1.17.1.0`: go-ethereum 1.17.1, the node itself (Autonity stays 1.1.2)
  - `v1.17.2.0`: go-ethereum 1.17.2, the node itself (Autonity stays 1.1.2)
  - `v1.17.3.0`: go-ethereum 1.17.3, the node itself (Autonity stays 1.1.2)
  - `v1.17.4.0`: go-ethereum 1.17.4, the node itself (Autonity stays 1.1.2)
  - `v1.17.5.0`: go-ethereum 1.17.5, the node itself (Autonity stays 1.1.2)
  - `v1.17.6.0`: go-ethereum 1.17.6, the node itself (Autonity stays 1.1.2)
  - `v1.17.7.0`: go-ethereum 1.17.7, the node itself (Autonity stays 1.1.2)
  - `v1.17.8.0`: go-ethereum 1.17.8, the node itself (Autonity stays 1.1.2)
  - `v1.17.9.0`: go-ethereum 1.17.9, the node itself (Autonity stays 1.1.2)
  - `v1.17.10.0`: go-ethereum 1.17.10, the node itself (Autonity stays 1.1.2)
  - `v1.17.11.0`: go-ethereum 1.17.11, the node itself (Autonity stays 1.1.2)
- Tags are annotated, with a message naming the Autonity version and the geth base.
- Every tag gets a GitHub release, titled `Smilodon PoS - Autonity <version> (GETH <base>)`.
- `params/version.go` holds the numbers:
  - `Version*` and `SmiloVersion*`: the go-ethereum base, set both. `geth version` prints `SmiloVersion*`.
  - `AutonityVersion*`: the last Autonity release ported.
  - `SmiloMinorPatch`: the `<n>` of the tag. Set it in the PR of the release.
- `AutonityVersionTendermint` in `params/autonity_contract.go` names the family of the delegated proof of stake contract (`0.10.1`, where it began) and selects how a genesis is prepared. 0.12.0, 0.13.0 and 0.14.0 changed the contract and did not change it; change it only for a contract which the old genesis code cannot prepare.

## Layout

All node code is in `src/blockchain/smilobft/`. The module is `go-smilo` and dependencies are vendored. The build needs cgo and a C compiler (`crypto/blst`, vendored by `.github/scripts/vendor-blst.sh`).

- `consensus/acn`: the consensus network of Tendermint chains (Autonity 0.13.0), its own p2p server between the committee members; the other engines have none.
- Consensus engines in `consensus/`: `tendermint` (Autonity, with the fault detector in `tendermint/accountability` and the message router in `tendermint/router`), `sport`, `sportdao`, `istanbul`.
- `contracts/autonity_tendermint_<version>`: the system contracts of Tendermint chains (Autonity, Accountability, Oracle, ASM), their Go code and bindings; the bytecode and ABI are in `params/generated`.
- `contracts/autonity`: the older contract, used by the other BFT engines.
- `cmn/acdefault`: bytecode and ABI of the default Tendermint contract.
- Private transactions go through blackbox (`PRIVATE_CONFIG`).

## Tests

```
go test $(go list ./src/blockchain/smilobft/... | grep -v '/consensus/test$')
go test -tags faulty ./src/blockchain/smilobft/consensus/sport/smilobftcore/   # byzantine validators
.github/scripts/consensus-tests.sh test '.'          # live Tendermint networks, hours
make test-e2e                                        # real geth and blackbox processes
make test-regression                                 # Docker specs
```

- Run the consensus tests through the script: each test needs its own process.
- **Requirement:** a pull request which ports go-ethereum, or changes the node (`core`, `eth`, `miner`, `consensus`, `trie`, `triedb`, the EVM), is only opened after the live consensus tests ran locally, on its head commit, through the script (the whole set `consensus-tests.sh test '.'`, or at least every group of the `consensus` matrix of `.github/workflows/ci.yml`: contract, topology, auto-mining, start-stop, byzantine-and-slow, base). `go test` of `consensus/test` times out, so never run it directly. The pull request says which tests ran and how they ended. CI runs the same tests on the pull request; the local run is what the notes of a release may claim for the commit, and it finds a failure before CI does.
- A batch of releases is verified on its head commit only: say so in the release notes, and do not claim that each commit alone passed the live tests.
- The Docker specs are a separate repository, cloned into `src/blockchain/regression`. Never add it to a go-smilo commit.
- A change which needs new specs needs a branch of the same name there. CI picks it up. Merge it no later than the go-smilo branch.

## Working rules

- Commits, pull requests and tags carry no AI attribution lines.
- `master` is protected, for admins too: the `ci` check must pass on a branch which is up to date with `master`. So merge one pull request at a time.
- Merge with merge commits.
- A change to consensus rules or state transition changes what old blocks replay to. Say so in the pull request.

## Fees

SmiloPay applies under every consensus engine. Read [Fees and SmiloPay](docs/fees.md) before changing anything about gas, fees or staking.

## Runbooks

- [Port an Autonity release](docs/runbooks/autonity-release.md)
- [Sync with go-ethereum](docs/runbooks/geth-sync.md)
- [Upgrade gotchas](docs/upgrade-gotchas.md): read before either, add to it after.
