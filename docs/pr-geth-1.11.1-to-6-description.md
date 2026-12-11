# Update go-smilo to go-ethereum 1.11.1 to 1.11.6 (the independent parts)

**TLDR:** six more releases of go-ethereum in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second, taken as in 1.11.0: what does not depend on the Shanghai fork, the Merge, the transaction pool package or the path-based trie storage. These releases are small (8 to 80 commits) and mostly belong to those parts. **No rule of any chain and no database format changes; the flags and `dumpconfig` values are the same as in 1.11.0 (plus what the table below says), and a data directory goes old -> new -> old -> new.** Read the pull request of 1.11.0 (#157) and `docs/runbooks/geth-sync.md` first.

**Why one pull request:** each release needs about 55 minutes of `ci` before its merge and again after it; the tags of 1.11.1 to 1.11.5 are on their own commits inside the pull request, which `ci` did not run alone (the unit tests of every package, `make test-e2e` and a mixed network ran locally at the tip, 1.11.6; the packages of each release ran at its commit).

## What changes, by release

- **1.11.1** (8 commits): nothing the node needs. The stricter body validation, the genesis state check by disk read and the withdrawals checks are Shanghai or the new trie API (not taken); the typo fixes and the removal of deprecated `math/rand` calls in tests are in.
- **1.11.2** (23 commits): `types.EmptyRootHash`, `EmptyCodeHash`, `EmptyTxsHash` ... are one set of names in `core/types/hashes.go` (the trie, the snap sync, the pruner and the snapshot code use them), the chain freezer table names are exported (`ChainFreezerHeaderTable`...), `rpc.Client.CallContext` keeps a JSON `null` result in a `json.RawMessage` (so `ethclient.getBlock` checks the header for `nil`, its fix is 1.11.3's), the genesis state accessor is keyed by the block hash (`CommitGenesisState`), `HexOrDecimal` accepts unquoted decimals (vendored `common/math`), the snap sync logs are merged.
- **1.11.3** (31 commits): the Ledger chunking fix (`usbwallet`), **the gas of a transaction which the miner does not include is given back to the block** (`GasPool.SetGas`; `commitTransaction` restored the state and not the pool), `ethclient` returns `NotFound` for a missing block instead of panicking (#26817). Metrics: more accurate CPU gauges (vendored).
- **1.11.4** (14 commits): the signer accepts every Solidity primitive type in EIP-712 data (`apitypes`), a typo of `p2p`.
- **1.11.5** (24 commits): the websocket frame size of the RPC client, discv5 passes invalid packets to the `Unhandled` channel, `admin_exportChain` writes its file with mode 0644 (it was 0777), `eth_getTransactionReceipt` does not overflow on a large index, uint256 in `rlp` (vendored).
- **1.11.6** (65 commits): **the miner drops all consecutive transactions of a sender whose transaction failed** (#27038), `geth account` and the unlocking do not panic when no keystore is available, `ethclient` returns a nil subscription on error, `UnpackLog` handles zero topics, the vendored `metrics` uses atomic types and `influxdb1-client/v2` (new vendored module), `holiman/uint256` is 1.2.2 (the vendored `log` needs it). `common.MakeName` is gone upstream: `cmd/wnode` and its whisper test have a local `makeName`.

## Not taken, with the reason

- Everything listed for 1.11.0, and in these releases: the transaction pool changes (`core/txpool`: DoS defenses #26648, future local transactions #26930, future churn #26907), `core.Message` as a plain struct (#25977), the chain head markers as headers (#26777: `core/blockchain.go` `currentSnapBlock`, `currentFinalBlock`), `EffectiveGasPrice` in receipts, withdrawals in `ethclient` and the engine API (`beacon/engine`), the flat call tracer and the `to` of the call tracer as a pointer (the native tracers of go-smilo differ), the 4844 header field and blob fee conversions, Shanghai on mainnet and Goerli (`params`), the trie API refactor (#26995), `--log.format`, `--log.vmodule`, log rotation (`cmd/geth` stays), the graphql storage fix and its race fixes, the `flock` dependency (`gofrs/flock`) for the freezer, the removal of the debug field of `vm.Config`.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package at each release.
- Unit tests of every package except `consensus/test` at the tip (results below), `make test-e2e`, and a network of `v1.11.0.0` and this binary together (every second node old); the old and the new binary compared as in the pull request before.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- **"Partial" is the word:** these tags say "go-ethereum 1.11.x, the independent parts", not that the node runs on 1.11.x.
- The discv5 and websocket changes ran in the unit tests of upstream only, not between nodes of different releases.
