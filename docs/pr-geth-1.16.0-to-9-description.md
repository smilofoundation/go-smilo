# Update go-smilo to go-ethereum 1.16.0 to 1.16.9 (the vendored library)

**TLDR:** ten releases of go-ethereum (1.16.0 to 1.16.9) in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second. **This is not a port of the node to 1.16:** the node code of go-smilo (`core`, `eth`, `les`, `light`, `miner`, `trie`, `core/state`, `consensus`) stays as in 1.11.x to 1.15.x (see #157 to #162 and `docs/runbooks/geth-sync.md`). What changes: the vendored `github.com/ethereum/go-ethereum` module (the 23 packages go-smilo imports) is 1.16.9, and two small changes forced by it. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.15.11.**

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.16.0 to 1.16.8 are on their own commits inside the pull request, which `ci` did not run alone. Every release commit builds and vets; the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip (1.16.9).

## What changes

- **The vendored module** is 1.16.9 (it was 1.15.11); its language level is 1.24 (`vendor/modules.txt` has `## explicit; go 1.24`), **`go.mod` stays at `go 1.22`** for the reason given in the 1.15 pull request.
- **`crypto/bn256` stays on the cloudflare implementation** (`.github/scripts/vendor-skip.txt`): 1.16.4 moves the bn256 precompile to `gnark-crypto` (a new module with its own bn254 code), and `core/vm` keeps the cloudflare code. The two vendored files that would import `gnark` are not taken.
- **`consensus/ethash/algorithm.go`:** `crypto.Keccak512` is gone from the vendored `crypto` (1.16.6); the seed hash uses `sha3.NewLegacyKeccak512` directly (same function).
- **The Docker specs compile against the vendored go-ethereum** (`make regression-geth`, the `replace` line of `build/regression.mod`, as in #161 and #162); the first commit of the branch, `go vet` of the specs passes here, the Docker run is `ci`'s.
- `params/version.go`, `CLAUDE.md` (release list), `go.mod`, `go.sum`, `build/regression.mod`.

## Not taken, with the reason

- Everything listed for 1.11.0 to 1.15.11, and: Osaka preparation (EIP-7594 PeerDAS blob cells, 7883 and 7823 modexp changes, 7939), the `gnark` bn256 precompile, the history expiry and `eth/protocols/eth` 69 changes, the new `triedb` and `rawdb` code, the blob pool changes, the tracer API (`tracing.Hooks` versions), the `ethclient/simulated` and `eth/catalyst` changes.

## Verified

Local, on the tree of the branch:

- `go build`, `go vet` and the `params` tests at each release commit.
- At the tip (1.16.9): unit tests of every package except `consensus/test` (127 packages pass), `make test-e2e` passes, a mixed network of the previous batch's binary (1.15.11) and this binary passes, `dumpconfig` keys and values are the same, config files load both ways, and a `--dev` data directory used old -> new -> old -> new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- **"Vendored library" is the word:** these tags say so in their notes; they do not say that the node runs on 1.16.x.
- The ethash seed hash is checked by the ethash unit tests only (no Tendermint chain uses ethash).
- The contract bytecode of Tendermint chains is unchanged (not rebuilt from Solidity: no `solc`).
