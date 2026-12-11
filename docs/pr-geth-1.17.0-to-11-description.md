# Update go-smilo to go-ethereum 1.17.0 to 1.17.11 (the vendored library): go-smilo is on the latest tag

**TLDR:** twelve releases of go-ethereum (1.17.0 to 1.17.11, the latest tag) in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second. **This is not a port of the node to 1.17:** the node code of go-smilo (`core`, `eth`, `les`, `light`, `miner`, `trie`, `core/state`, `consensus`) stays as in 1.11.x to 1.16.x (see #157 to #163 and `docs/runbooks/geth-sync.md`). What changes: the vendored `github.com/ethereum/go-ethereum` module (the 24 packages go-smilo imports) is 1.17.11. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.16.9.** After this pull request the version of go-smilo reads 1.17.11 and the node is what it was at 1.11.6 plus the leaf packages and API fixes of the pull requests since.

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.17.0 to 1.17.10 are on their own commits inside the pull request, which `ci` did not run alone. Every release commit builds and vets; the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip (1.17.11).

## What changes

- **The vendored module** is 1.17.11 (it was 1.16.9); its language level is 1.25 (`vendor/modules.txt`: `## explicit; go 1.25`), **`go.mod` stays at `go 1.22`** for the reason given in the 1.15 pull request.
- **`golang.org/x/sys` is v0.39.0** (it was a 2020 version): the new vendored `crypto/keccak` of 1.17.0 needs `cpu.IsBigEndian`. `x/sys` is vendored for `cpu`, `unix`, `windows` and `windows/registry`; its internal `unsafeheader` package is gone upstream.
- **`crypto/keccak`** is a new vendored package of go-ethereum (the keccak code moved out of `x/crypto/sha3`).
- **The Docker specs compile against the vendored go-ethereum** (`make regression-geth`, the `replace` line of `build/regression.mod`, as in #161 to #163); the first commit of the branch, `go vet` of the specs passes here, the Docker run is `ci`'s.
- `params/version.go`, `CLAUDE.md` (release list), `go.mod`, `go.sum`, `build/regression.mod`.

## Not taken, with the reason

- Everything listed for 1.11.0 to 1.16.9, and: Osaka (the Fusaka fork: PeerDAS cell proofs, `MODEXP` changes, `CLZ`, the 2^24 gas cap of EIP-7825), Amsterdam preparation (block-level access lists), the new transaction types, the `eth/protocols/eth` 70 changes, the `rpc` and `ethclient` interface changes of the Engine API, `log` stays at 1.13.5.

## Verified

Local, on the tree of the branch:

- `go build`, `go vet` and the `params` tests at each release commit.
- At the tip (1.17.11): unit tests of every package except `consensus/test` (two tests failed once under heavy load of the machine, see below; both pass when run again, 144 tests of `core` and `cmd/geth` pass in one run), `make test-e2e` passes, a mixed network of the previous batch's binary (1.16.9) and this binary passes, `dumpconfig` keys and values are the same, config files load both ways, and a `--dev` data directory used old -> new -> old -> new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Flakes seen, said plainly

- `TestDevModeTraceCall` (`cmd/geth`): the child `geth` is killed after 5 s by the test harness; under a load average of 12 it had not printed its answer. `internal/cmdtest` waits 30 s now (the last commit of #160, the pull request of 1.13).
- `TestTransactionIndices` (`core`): once, the transaction index tail was not at 67 within its 10 s wait on the loaded machine; not reproduced (5 of 5 and a full run pass, 40 runs under 24 busy loops, 30 runs with one OS thread). **Not explained.** The failing step (tail 67) is the first insert after the chain is reopened on a database with ancients, and `maintainTxIndex` subscribes to the head events only after it reindexed the ancients, so a head event posted before that is lost: that would give this failure, but I did not prove it, and I did not change the production code for it.

## Not verified, said plainly

- **"Vendored library" is the word:** these tags say so in their notes; they do not say that the node runs on 1.17.x.
- The contract bytecode of Tendermint chains is unchanged (not rebuilt from Solidity: no `solc`).
