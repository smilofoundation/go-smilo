# Update go-smilo to go-ethereum 1.15.0 to 1.15.11 (the vendored library)

**TLDR:** twelve releases of go-ethereum (1.15.0 to 1.15.11) in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second. **This is not a port of the node to 1.15:** the node code of go-smilo (`core`, `eth`, `les`, `light`, `miner`, `trie`, `core/state`, `consensus`) stays as in 1.11.x to 1.14.x (see #157 to #161 and `docs/runbooks/geth-sync.md`); 1.15 is the Prague release, built on the parts not taken. What changes: the vendored `github.com/ethereum/go-ethereum` module (the 23 packages go-smilo imports) is 1.15.11, and the places where the vendored API forced a change. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.14.13.**

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.15.0 to 1.15.10 are on their own commits inside the pull request, which `ci` did not run alone. Every release commit builds and vets; the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip (1.15.11).

## What changes

- **The vendored module** is 1.15.11 (it was 1.14.13). Its language level is 1.23 (from 1.15.3); **`go.mod` stays at `go 1.22`**, because `go 1.23` makes the `go` command check `vendor/modules.txt` for every module and package the vendored code mentions, and the vendor directory of go-smilo is pruned to what it imports. `vendor/modules.txt` has `## explicit; go 1.23` for go-ethereum. `golang.org/x/crypto/blake2b` is vendored (the vendored `crypto` imports it).
- **Forced by the vendored API:** `metrics` is a set of structs now (1.15.0): `*metrics.Meter`, `*metrics.Gauge`, `*metrics.Counter`..., `metrics.Enabled()` is a function and `NilMeter`/`NilGauge` are `NewInactiveMeter()`/`NewGauge()`. This touches the declarations and the `if metrics.Enabled` guards of `consensus/tendermint` (backend, core, router), `consensus/sport`, `consensus/sportdao`, `consensus/istanbul`, `core/state`, `core/rawdb`, `ethdb/leveldb`, `eth/downloader`, `eth/protocols`, `p2p` and `contracts/autonity_tendermint_0130`; the behavior is the same.
- **`crypto/secp256k1` stays as in 1.15.5** (`.github/scripts/vendor-skip.txt`): 1.15.6 replaces libsecp256k1 (191 files in a new layout) and the sync script does not copy the C sources below the package directory.
- **The Docker specs compile against the vendored go-ethereum** (`make regression-geth`, the `replace` line of `build/regression.mod`, as in #161); the first commit of the branch, `go vet` of the specs passes here, the Docker run is `ci`'s.
- `params/version.go`, `CLAUDE.md` (release list), `go.mod`, `go.sum`, `build/regression.mod`.

## Not taken, with the reason

- Everything listed for 1.11.0 to 1.14.13, and: Prague (EIP-7702 set-code transactions, EIP-2537 BLS precompiles, EIP-7623 calldata cost, 2935, 7251, 7002, 7685), the new `core/history` and `ethstore` code, the `triedb`/`pathdb` defaults, the blob pool and txpool changes, the engine API v4, `eth/protocols/eth` 69, the `rlpx` and `p2p` changes which depend on the new `log`, the `ethclient` simulated backend.

## Verified

Local, on the tree of the branch:

- `go build`, `go vet` and the `params` tests at each release commit.
- At the tip (1.15.11): unit tests of every package except `consensus/test` (127 packages pass), `make test-e2e` passes, a mixed network of the previous batch's binary (1.14.13) and this binary passes, `dumpconfig` keys and values are the same, config files load both ways, and a `--dev` data directory used old -> new -> old -> new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- **"Vendored library" is the word:** these tags say so in their notes; they do not say that the node runs on 1.15.x.
- The metric names and their values were not compared between the old and the new binary (the declarations changed, not the names).
- The contract bytecode of Tendermint chains is unchanged (not rebuilt from Solidity: no `solc`).
