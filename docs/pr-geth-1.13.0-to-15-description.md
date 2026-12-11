# Update go-smilo to go-ethereum 1.13.0 to 1.13.15 (the vendored library)

**TLDR:** sixteen releases of go-ethereum in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second (1.13.0 to 1.13.15, in order). **This is not a port of the node to 1.13:** the node code of go-smilo (`core`, `eth`, `les`, `light`, `miner`, `trie`, `core/state`, `consensus`) stays as in 1.12.2 and 1.11.x, because 1.13 is built on the parts not taken in 1.11.0 (the transaction pool package, Shanghai and the Merge, Cancun, the path-based trie storage, the `log/slog` logger). What changes: the vendored `github.com/ethereum/go-ethereum` module (the 25 packages go-smilo imports) is 1.13.15, and the few places where the vendored API forced a change. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.12.2.** Read #157, #158, #159 (1.12) and `docs/runbooks/geth-sync.md` first.

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.13.0 to 1.13.14 are on their own commits inside the pull request, which `ci` did not run alone. Every release commit builds and vets (`go build`, `go vet`, and the `params` tests); the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip (1.13.15).

## What changes

- **The vendored module** is 1.13.15 (it was 1.12.2) and **only the 25 packages go-smilo imports are vendored now** (37 packages nobody imports are removed from `vendor/`, `vendor/modules.txt` lists the 25).
- **The logger is not updated:** go-ethereum 1.13.6 builds `log` on `log/slog` (`log.Lvl`, `log.Handler`, `log.TerminalFormat`, `log.Lazy`, `SetHandler` and the glog handler are gone). go-smilo's callers (`internal/debug`, the tendermint code which uses `log.Lazy`, the tests which make a logger) are not ported, so the vendored `log` files are frozen at 1.13.5 (`.github/scripts/vendor-skip.txt`, with the reason). The rest of the vendored module does not use the new logger API.
- **Forced by the vendored API:** `metrics.NewMeterForced` is gone (1.13.1) and `Rate1` moved to the snapshot (`consensus/ethash`: **the ethash hashrate is 0 when the metrics are off**; no Tendermint chain uses ethash), `common.Address.Hash` is gone (1.13.3: `core/vm/contracts_autonity.go` and two tests), the registry of `consensus/test` has no `UnregisterAll`, and four files import go-smilo's own `p2p/enode`, `rpc` and root package instead of the vendored ones (`accounts/abi/bind/util.go`, `core/types/permissions_cache.go`, `signer/core/stdioui.go`, `consensus/istanbul/backend/api.go`).
- `params/version.go`, `CLAUDE.md` (release list), `go.mod`, `go.sum`, `build/regression.mod`.

## Fixed here, found while testing

- A test line of `core/vm/contracts_test.go` (the removed `Address.Hash`) was broken by a mechanical edit and did not compile from the 1.13.3 commit on; it is corrected in the 1.13.3 commit itself, so every release commit of this pull request compiles its tests.

- **`internal/cmdtest` waits 30 s for the child process instead of 5** (the last commit of this pull request): `TestDevModeTraceCall` failed once at the 1.17.11 tip when the machine had a load average of 12 (the child `geth` had not answered after 5 s). The test passes when run again.

## Not taken, with the reason

- Everything listed for 1.11.0 and 1.12.0 to 1.12.2, and: Cancun (EIP-4844 blobs, `Header.BlobGasUsed`, the blob pool, beacon root), the new snapshot and `triedb` code, the `log/slog` logger, the verkle and the `pathdb` code, the `simulated` backend, the engine API changes, `eth/protocols/snap` on the new trie API.

## Verified

Local, on the tree of the branch:

- `go build`, `go vet` and the `params` tests at each release commit.
- At the tip (1.13.15): unit tests of every package except `consensus/test`, `make test-e2e`, a mixed network of the previous batch's binary (1.12.2) and this binary, and the old and the new binary compared (flags, `dumpconfig`, config files both ways, a `--dev` data directory used old, new, old, new). Results: unit tests of 125 packages pass, and `core/vm` passes after the fix below (its test file did not compile in the first run); `make test-e2e` passes, the mixed network passes, `dumpconfig` keys and values are the same, config files load both ways, and a `--dev` data directory used old -> new -> old -> new keeps its blocks and balances. The e2e and mixed runs ran on the tree before the one-line test fix below.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- **"Vendored library" is the word:** these tags say so in their notes; they do not say that the node runs on 1.13.x.
- The vendored code paths go-smilo uses (`accounts/abi`, `crypto`, `rlp`, `trie` helpers, `metrics`, `params`, `common`) ran in go-smilo's tests, not between nodes of different releases.
- The contract bytecode of Tendermint chains is unchanged (not rebuilt from Solidity: no `solc`).
