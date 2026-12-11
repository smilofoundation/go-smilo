**TLDR:** go-ethereum 1.10.5, the twenty-fourth step: 73 upstream commits, 98 files, 27 of them with conflicts in our tree. New for users: **`eth_feeHistory`**, **`miner_setGasLimit`**, **`txpool_contentFrom`**, the clique `getSigner` API, and the JS tracers get the block hash, transaction hash and index of what they trace. Inside: the block hash leaves `StateDB.Prepare` (every caller of ours changes), `--vm.evm`, `--vm.ewasm` and their config fields are removed upstream (**kept here as deprecated no-ops**), the dead console modules `accounting`, `chequebook` and `swarmfs` go (**`shh` stays**), and one fix of 1.10.6 is taken along: the decoding of legacy stored receipts, which 1.10.5 removes and 1.10.6 puts back. **Not taken:** `ethclient/gethclient`, the Ethereum London block number and CHT updates. No consensus rule changes (London stays off), no database format change, **no new key in the config file** (checked on both binaries).

## Behaviour which changes

- **New RPC methods** (checked on a `--dev` node, absent in v1.10.4.0):
  - `eth_feeHistory` (`35dbf7a8a`, `dea71556c`): with London off every base fee is 0 (`eth.feeHistory(1,"latest",[50])` answers `baseFeePerGas: ["0x0","0x0"]` and a reward of `0x0` on an idle chain). The limits of its history (`MaxHeaderHistory`, `MaxBlockHistory`) are fields of `gasprice.Config`; **they are `omitempty` and 0 (no limit) by default, so the config file has no new key.** The light client gets upstream's limits (300 and 5).
  - `miner_setGasLimit` (`d21a06961`): sets the gas ceiling which the block producer strives for. Not run on a network; the consensus bounds of the gas limit still apply.
  - `txpool_contentFrom` (`c49e065fe`: answers `{pending: {}, queued: {}}` for an account without transactions), `clique_getSigner` (`b9e6e4372`: `clique.getSigner("0x1")` answers the account which signed block 1 on a `--dev` chain). **`clique.getSigner("latest")` makes the handler panic** (`method handler crashed`, recovered by the RPC layer, the node goes on): it is upstream's code of 1.10.5, which later steps fix (`#23832`, `#23961`). Clique is only the dev and test engine here.
- **JS tracers** see `ctx.blockHash`, `ctx.txIndex` and `ctx.txHash` (`29905d86a`): go-smilo's own `debug_trace*` (`eth/api_tracer.go`, which runs the private state) passes them from each of its four call sites, and `debug_traceCall` passes an empty context. The tracer is also faster (`f5f906dd0`) and the precompile addresses of the tracers are right (`1b5582acf`).
- **`StateDB.Prepare` no longer takes the block hash** (`686b2884e`) and `GetLogs` takes it. Callers of ours: both `ApplyTransaction` paths, the miner, the prefetcher, `retesteth`, the three BFT backends and the two Autonity contracts. The block hash of a receipt is `header.Hash()` in each (the same value as before in `Process`; in the miner it was the zero hash, and the worker sets it when the block is sealed).
- **Removed upstream, kept here:** `--vm.evm` and `--vm.ewasm` (`5441a8fa4`: no-ops) and the config fields `EVMInterpreter` and `EWASMInterpreter`. The two flags stay as deprecated flags with no effect (checked: a node starts with `--vm.evm=x`, as on v1.10.4.0), and a config file with the two fields loads (`deprecated()` skips them, `ec88bd0cd`). `TestConfigWithRemovedInterpreterFields` fails without it (`field 'EWASMInterpreter' is not defined`). `core/vm` loses `Config.EWASMInterpreter`, `Config.EVMInterpreter` and the `Interpreter` interface with its list: the EVM has one interpreter. **A chain config with `ewasmBlock` set no longer panics when the EVM is created** (upstream removed that branch): none of ours sets it.
- **Console:** `accounting`, `chequebook` and `swarmfs` are no longer in the module list. They served nothing (`typeof chequebook` is `undefined` on v1.10.4.0 too). Upstream also drops `shh`: **`shh` stays** (`typeof shh` is `object`, checked; `TestConsoleModulesOfGoSmilo` guards it).
- **Legacy receipts** (`370680a7a`, from 1.10.6): 1.10.5 removes the decoding of receipts stored in the formats of go-ethereum before 1.8 (`LogForStorage`, v3 and v4) and 1.10.6 reverts it. A database of an old Quorum node can still have them, so it is taken here with upstream's tests.
- **Fixes:** a `setHead` to the genesis block no longer leaves a bad parent hash (`bd566977e`), the transaction journal is not executable (`4dde0665c`), `les` does not hang at shutdown (`6ed812db1`), an unknown disconnect reason code no longer indexes past the table of reasons in `p2p` (`5afc82de6`), the downloader allows more block bodies (`2d4eff21c`), `ethstats` has the full node interface right after EIP-1559 (`6b6d3190c`), the trie prefetcher allocates less (`8fe47b0a0`), fixes of the transaction RPC (`846badc48`).
- `geth version` shows `1.10.5.0` and `GETH Version: 1.10.5-stable`.

## Security

- Advisories of go-ethereum, by range, with 1.10.5 inside it: CVE-2021-41173 (a crash through a `snap/1` request, fixed upstream in 1.10.9), CVE-2022-29177 (fixed in 1.10.17), CVE-2023-40591 (fixed in 1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it. Do not rely on the `snap` protocol with untrusted peers.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- `ethclient/gethclient` (a client for the `geth` RPC namespaces): its `CreateAccessList` needs `eth_createAccessList`, which go-smilo does not serve (not taken since 1.10.2), and nothing of ours uses it.
- The London block number of Ethereum's mainnet (`ff4ff30a6`) and the CHT updates: go-smilo's chain configs have no London block, and the test of `core/forkid` keeps go-smilo's hashes.
- The fee history limits as keys of the config file, the default of `IgnorePrice` (see 1.10.4), `build/ci.go`, the Docker and Travis files, the fuzzer directives, `cmd/puppeth`'s base image fix.
- Modules: `go.mod` moves only `go-ethereum`. `go get` of 1.10.5 moves a dozen other modules (`cloudflare-go`, `mmap-go`, `memsize`, `protobuf`, `x/text`, `x/time` and others) which our vendored packages do not need.

## Tests

- New, each shown to fail without its fix:
  - `cmd/geth/vmflags_test.go`: a config file with the two removed fields loads (fails with `field 'EWASMInterpreter' is not defined`), and the two flags stay in the app.
  - `internal/web3ext/web3ext_test.go`: the console modules of go-smilo, `shh` among them.
  - `miner/receipts_test.go`: the receipts of the pending block are a copy.
  - `core/types/receipt_test.go` (upstream's, from 1.10.6): legacy receipts of the v3 and v4 formats decode.
- Adapted: the gas price oracle tests take the new `pending` argument and our `TestIgnorePriceDefault` too, `eth/tracers` tests take our two states and no catalyst block, `cmd/evm` keeps `--IsPrivate`.
- Found by the unit run: `TestChainIndexerWithChildren` failed once in a full parallel run (`Canonical section count mismatch: have 501, want 502`) and passed 5 of 5 alone and in the run of the chain. The test and `core/chain_indexer.go` are unchanged from go-smilo's base: it waits 3 seconds for a background section.

## Checked

- Vet of all packages: no compile error.
- On the final tree of the code (the three new tests and the documents came after the run, and were run alone): the unit tests of all packages (one run, 102 of 103 packages ok, the one failure being the flaky test above; the second run of the chain, 103 ok), the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of the merge commit of 1.10.4 (`85b68b4aa`) and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and all 42 Docker specs (16, 21 and 5): all exit 0.
- Binaries of the merge commit of 1.10.4 and of this branch: config files load both ways with no new key, a `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line, the commands are the same, the flags differ by nothing visible (`--vm.evm` and `--vm.ewasm` are hidden as deprecated and accepted), `typeof shh` is `object`, `eth.gasPrice` is 1 on both, no block has a base fee.
- Not run: `eth_feeHistory` on a chain with transactions and priced blocks, `miner_setGasLimit` on a network, `txpool_contentFrom` with transactions, `clique.getSigner` with a hash or an RLP blob, a database with legacy receipts (upstream's unit tests only), the `ctx` fields of a JS tracer through go-smilo's `debug_trace*` (the tracer unit tests of upstream, our call sites compile and nothing else ran them).
