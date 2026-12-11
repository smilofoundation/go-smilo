# Update go-smilo to go-ethereum 1.14.0 to 1.14.13 (the vendored library)

**TLDR:** thirteen releases of go-ethereum (1.14.0 to 1.14.13; **there is no 1.14.1**, upstream never tagged it) in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second. **This is not a port of the node to 1.14:** the node code of go-smilo (`core`, `eth`, `les`, `light`, `miner`, `trie`, `core/state`, `consensus`) stays as in 1.11.x to 1.13.x (see #157 to #160 and `docs/runbooks/geth-sync.md`). What changes: the vendored `github.com/ethereum/go-ethereum` module (the 24 packages go-smilo imports) is 1.14.13, the Go language level is 1.22, and the places where the vendored API forced a change. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.13.15.**

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.14.0 to 1.14.12 are on their own commits inside the pull request, which `ci` did not run alone. Every release commit builds and vets; the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip (1.14.13).

## What changes

- **The vendored module** is 1.14.13 (it was 1.13.15). **The language level of `go.mod` follows it: 1.21 at 1.14.0 (`clear` is in the vendored code), 1.22 at 1.14.9.** `vendor/modules.txt` has the same levels.
- **Two packages go-smilo copies into its own tree** because upstream changes them in a way go-smilo cannot follow yet, as they were in 1.13.15: `crypto/bls12381` (1.14.0 removes it from go-ethereum: the precompiles use `gnark-crypto`; `core/vm/contracts.go` keeps the BLS12-381 precompiles of 1.13.15) and `accounts/usbwallet/trezor` (1.14.8 regenerates it for `google.golang.org/protobuf`, which `usbwallet` does not use). They are no longer vendored.
- **Forced by the vendored API:** `metrics.EnabledExpensive` is gone (1.14.0: `core/state` checks `metrics.Enabled` now, so **the state timers run whenever the metrics are on, not only with `--metrics.expensive`**; the flag still exists), `math.BigMin` and `math.BigMax`, `math.MaxUint64`..., `math.BigPow` are gone from `common/math` (1.14.12: `cmn.BigMin` and `cmn.BigMax` replace them, the constants are the standard `math` ones, a test has a local `bigPow`).
- **The Docker specs compile against the vendored go-ethereum** (the last commit of the branch, before the merge of `master`): they used to build against the upstream module, which cannot match the packages go-smilo freezes (`log`, later `secp256k1` and `bn256`); #160 pinned `build/regression.mod` to 1.13.5 as a stop gap, this replaces the pin. `make regression-geth` copies `vendor/github.com/ethereum/go-ethereum` to `build/geth-vendored` and `regression.mod` has the `replace` line. `go vet` of the specs passes here; the Docker run is `ci`'s.
- `params/version.go`, `CLAUDE.md` (release list), `go.mod`, `go.sum`, `build/regression.mod`.

## Not taken, with the reason

- Everything listed for 1.11.0 to 1.13.15, and: the transaction pool and blob pool changes, Cancun on the state transition (blobs, `BLOBHASH`, `TSTORE`, EIP-4788, 6780), Prague preparation (EIP-7702, 2935, 7251...), the beacon engine API, the new snapshot and `triedb` code, `pathdb`, the `log/slog` logger (the vendored `log` stays at 1.13.5), the flat call tracer rewrite, `core.Message` changes.

## Verified

Local, on the tree of the branch:

- `go build`, `go vet` and the `params` tests at each release commit.
- At the tip (1.14.13): unit tests of every package except `consensus/test`, `make test-e2e`, a mixed network of the previous batch's binary (1.13.15) and this binary, and the old and the new binary compared (flags, `dumpconfig`, config files both ways, a `--dev` data directory used old, new, old, new): unit tests of 127 packages pass, `make test-e2e` passes, the mixed network passes, `dumpconfig` keys and values are the same, config files load both ways, and a `--dev` data directory used old -> new -> old -> new keeps its blocks and balances; the `ethereum/tests` vectors (`tests` package) run too.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- **"Vendored library" is the word:** these tags say so in their notes; they do not say that the node runs on 1.14.x.
- The precompiles of go-smilo are the ones of 1.13.15 (the BLS12-381 code is a copy): the precompile changes of 1.14 are not in.
- The contract bytecode of Tendermint chains is unchanged (not rebuilt from Solidity: no `solc`).
