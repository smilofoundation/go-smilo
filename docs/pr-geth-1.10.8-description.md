**TLDR:** go-ethereum 1.10.8, the twenty-seventh step: 18 upstream commits, 50 files, 19 of them with conflicts in our tree. The RPC field `miner` of a block is the sealer which the engine reports, not the coinbase of the header (on a `--dev` chain it was the zero address, now it is the signer). `eth_feeHistory` has limits (1024 blocks by default). The message type has `IsFake()` where it had `CheckNonce()`, with the opposite meaning (the sender-is-EOA check of 1.10.7 follows it). The EVM analyses code faster, and `clef`'s API types no longer depend on `internal/ethapi`. **Not taken:** the InfluxDB v2 exporter of metrics (a client library which go-smilo does not vendor). No consensus rule changes (the rule of 1.10.7 is only moved), no database format change, no change of the config file, no change of the commands or the flags (compared on both binaries).

## Behaviour which changes

- **`miner` in the RPC output of a block** (`57feabea6`): it is `engine.Author(header)`. On Clique (the dev and test engine) it is the signer, checked on a `--dev` chain: `eth.getBlock(1).miner` is the zero address on v1.10.7.0 and the signer here (`clique.getSigner("0x1")` agrees). On ethash it is the coinbase as before. **On the BFT engines (Sport, SportDAO, Istanbul, Tendermint) `Author` is the proposer recovered from the seal**, so the field shows the proposer where it showed the coinbase of the header. Not looked at on a BFT network by hand: the end to end and consensus tests pass, and none of them reads the field.
- **`eth_feeHistory`** (`f38abc55f`, `#23422`): the limits are 1024 blocks (headers) and 1024 (with reward percentiles) for a full node and 300 and 5 for a light one. go-smilo's config files have no keys for them (the release before refuses a key it does not know), so an unset limit is the default: go-ethereum's `NewOracle` takes 0 as invalid and makes it 1, which would have limited every answer to one block. `TestFeeHistoryLimitsDefault`.
- **`types.Message`**: `IsFake()` replaces `CheckNonce()` and means the opposite (`d02c60536`). A transaction is not fake: it has its nonce and its sender checked, and **the sender-is-EOA check of 1.10.7 is in that block**, so a call (`eth_call`, estimates, tracers) may come from a contract. `NewMessage`'s last argument is `isFake` now: all callers of go-smilo's own tests were turned round (`core/fee_rules_test.go`, the state transition tests, the light and les test messages), and the `callmsg` types of the simulated backend and of the tests say `IsFake() == true`. Go code outside this repository which implements `core.Message` or calls `types.NewMessage` has to follow.
- **Faster code analysis** (`1d9957319`): the jump destination analysis of the EVM is rewritten. Every contract runs through it, so the unit tests of `core/vm`, the whole `core` package and the end to end networks (which deploy and call contracts) are the evidence: all pass.
- **`core/rawdb`**: the freezer table reads sequentially where it can (`5f98020a2`). **`accounts/external`**: a chain id of 0 is "not set" for the `clef` API (`0a68558e7`). **`clef`'s `apitypes`** no longer imports `internal/ethapi`: `SendTxArgs.ToTransaction` builds the transaction itself, and go-smilo's `IsPrivate` still marks a private one (`#23362`).
- **`--nousb`** is in the list of deprecated flags (`16ecdd583`); it still works and is listed with the aliased ones.
- **eth/65:** upstream dropped it and put it back in this release (`d3f018fde`, `c368f728c`): nothing changes for go-smilo.
- `geth version` shows `1.10.8.0` and `GETH Version: 1.10.8-stable`.

## Security

- Advisories of go-ethereum, by range, with 1.10.8 inside it: CVE-2021-41173 (a crash through a `snap/1` request, fixed upstream in 1.10.9), CVE-2022-29177 (fixed in 1.10.17), CVE-2023-40591 (fixed in 1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it. Do not rely on the `snap` protocol with untrusted peers.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- **The InfluxDB v2 exporter** (`690248576`: `--metrics.influxdbv2`, `--metrics.influxdb.token`, `.bucket`, `.organization`, the file `metrics/influxdb/influxdbv2.go` and four more fields of `metrics.Config`): it needs `github.com/influxdata/influxdb-client-go/v2` and its dependencies, which go-smilo does not vendor, and its defaults (token `test`, bucket and organization `geth`) would have written three new keys into every config file. The v1 exporter stays. **`.github/scripts/vendor-skip.txt` is new:** the vendor sync leaves the two files out (`metrics/influxdb/influxdbv2.go` and `metrics/config.go`), so the next syncs do not bring them back. Taking v2 later means vendoring the library and removing the two lines.
- The VM reference tests of upstream (`#23350` deleted them): go-smilo keeps its `tests/vm_test*.go` and `gen_vmexec.go` as they were (the merge had changed them and the vectors no longer parsed: restored). `tests/testdata` (a submodule) is not moved. The Calaveras testnet is removed upstream and was never in go-smilo.
- The deprecation of `--miner.gastarget` stays out (see 1.10.7).
- Modules: `go.mod` moves only `go-ethereum`; `build/regression.mod` follows.

## Tests

- New, each shown to fail without its fix:
  - `eth/gasprice/gasprice_test.go` `TestFeeHistoryLimitsDefault`: unset limits are 1024, set ones are kept, invalid ones are 1. Without the default the oracle has a limit of 0.
- Adapted: `TestSenderWithCodeIsRefused` follows `IsFake` (a transaction is not fake: refused; a fake call is not refused); the state transition, fee rule and light/les tests use the new meaning of the last argument of `NewMessage`; `tests/init_test.go` has the VM directory again.
- Found by comparing the binaries and the tests rather than by the unit tests alone: the merge took out nothing this time, but it did turn the VM reference tests off by changing their helper files (`TestVM` failed on every vector: `cannot unmarshal "0x01" into a *big.Int`), and its duplicates of a test helper (`vmTestBlockHash`) did not compile.

## Checked

- Vet of all packages: no compile error.
- The unit tests of all packages, the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of the 1.10.7 pull request and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and all 42 Docker specs (16, 21 and 5): all exit 0.
- Binaries of the 1.10.7 merge commit and of this branch: config files load both ways with no new key, a `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line, the commands and the flags are the same, `typeof shh` is `object`, `eth.gasPrice` is 1 on both, a transaction and an estimate work on both, `eth.feeHistory` answers on both (and takes hex).
- Not run: the `miner` field on a BFT network, `clef` against this node, a contract-heavy benchmark of the new code analysis.
