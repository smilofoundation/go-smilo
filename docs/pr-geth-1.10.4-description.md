**TLDR:** go-ethereum 1.10.4, the twenty-third step: 101 upstream commits, 263 files. It is **EIP-1559 and the London fork**: the transaction type 2 (`DynamicFeeTx`), the base fee in the header, fee cap and tip in the state transition, the pool and the RPC. **The code is in and the fork is off in every network of go-smilo** (no chain config has `londonBlock`, and `params/forks_inactive_test.go` checks it), so no block, transaction or genesis hash changes. New for users: `eth_maxPriorityFeePerGas`, `--gpo.ignoreprice`, `--override.london` (replaces `--override.berlin`), `effectiveGasPrice` in receipts, and the bound contracts and the `ethclient` know the fee fields. **Not taken:** upstream's new defaults (snap sync, an RPC gas cap of 50 million), the London block numbers of the Ethereum testnets, the Calaveras testnet flag, `catalyst` leftovers, the build files. No consensus rule changes, no database format change, no change of the config file keys (checked on both binaries).

## Behaviour which changes

- **London is off, EIP-1559 is in the code** (`966ee3ae6`, `2d716c4b0`, `5cff9754d`, `c503f98f6` and the ones around):
  - A header has an optional `BaseFee` (RLP: absent when London is off, so headers of go-smilo encode as before) and `Genesis` has `baseFeePerGas`.
  - The state transition takes fee cap and tip (`GasFeeCap`, `GasTipCap`) and pays the block producer the effective tip. **go-smilo's own rules come first:** the SmiloPay check of `buyGas` runs before the balance check, a gas price is refused on a chain with `IsGas` off, and refunds follow `IsGasRefunded`.
  - The pool refuses a type 2 transaction while London is off. Type 2 needs Berlin, which is off too, so a `DynamicFeeTx` cannot be signed or accepted on any network of go-smilo.
  - **The genesis header only gets a base fee when London is on.** Upstream puts `Genesis.BaseFee` in the header whenever the genesis has one; that changed the hash of a `--dev` genesis and put a base fee in every block of a `--dev` chain (found on the binary, `eth.getBlock(0).baseFeePerGas`; the unit tests passed). `TestGenesisBaseFeeOnlyWithLondon` fails with upstream's lines.
- **RPC:**
  - `eth_maxPriorityFeePerGas` is new (`eth.maxPriorityFeePerGas` in the console). On a `--dev` node it answers `1`, and `eth_gasPrice` still answers `1`, as on v1.10.3.0.
  - `eth_sendTransaction`, `eth_call` and `eth_estimateGas` take `maxFeePerGas` and `maxPriorityFeePerGas` (`TransactionArgs`, the merge of `CallArgs` and `SendTxArgs`, `#22718`). While London is off, `eth_sendTransaction` refuses them (`maxFeePerGas or maxPriorityFeePerGas specified but london is not active yet`, checked on the binary) and a call ignores them and uses `gasPrice` or 0 (checked: the call answers as on v1.10.3.0). go-smilo's private fields (`privateFor`, `privateFrom`) stay.
  - Receipts and GraphQL get `effectiveGasPrice` (`aa69d3615`): the gas price of the transaction while London is off. Blocks get `baseFeePerGas` only when the header has one.
- **Flags:** `--override.london` replaces `--override.berlin` (the ethconfig key `OverrideBerlin` becomes `OverrideLondon`: a config file which sets it is refused, none of ours does); new `--gpo.ignoreprice` (the gas price oracle leaves out transactions whose tip is **below** it, default 2 wei, so a tip of 0 or 1 wei is not sampled; **the default is not written to the config file**, see below).
- **Bound contracts and `ethclient`:** `TransactOpts` has `GasFeeCap` and `GasTipCap`, `ethclient` has `SuggestGasTipCap`, and the simulated backend has fee fields and simulated reorgs (`#22624`). With no base fee, `Transact` asks `SuggestGasPrice` as the releases before did, so a bound contract still works against a node of v1.10.3.0 and before, which has no `eth_maxPriorityFeePerGas` (`TestTransactWithoutLondonAsksTheGasPrice`; upstream asks the tip there). `CallMsg` has the new fields.
- **clef** signs type 2 transactions (`#22966`); go-smilo's private flag keeps working.
- **`--dev`** uses the light key derivation for its account (`#22949` and the line in `cmd/utils`), so it starts faster; keystore files record their parameters, so every release reads them.
- **tx pool:** `RemotesBelowTip`, price bump on the fee cap and tip, `Slots()` of the lookup. `eth_gasPrice` is the oracle's answer, and the oracle changed (`#22722` in 1.10.3, the ignore price here). **Not measured on a chain with priced transactions** (`--dev` has `IsGas` off and refuses a price): the answer on an idle `--dev` node is 1 on both binaries, and the unit tests cover the oracle.
- The configured mining reward is enforced after London too (`7e915ee37`); not reachable while London is off.
- Smaller: `cmd/puppeth` loses the Mist wallet module, `db inspect` has a meta data section, the `eth66` test suite of `cmd/devp2p` is merged into the suite, `p2p/msgrate` clamps, `rlp` decodes small integers faster, `ethstats` parses `@` and `:` in a node name, a peer is unregistered when its handler exits (`#22908`), fastcache 1.6.0, uint256 1.2.0, snappy 0.0.3.
- `geth version` shows `1.10.4.0` and `GETH Version: 1.10.4-stable`.

## Not taken, and kept as go-smilo has it

- **Snap sync as the default** (`9aaa4208a`): `--syncmode` stays `fast`. Snap sync of go-smilo's six-field accounts has only run in unit tests. `--syncmode snap` still works.
- **RPC gas cap of 50 million** (`be1267ced`): the default stays 0, no cap, as `TestRPCGasCap` pins. A non-zero default would also appear in the config file.
- **A default for `IgnorePrice`:** the oracle uses 2 wei when the field is not set, and the defaults of `ethconfig` do not set it. Upstream's `FullNodeGPO` sets it, which writes a new key `IgnorePrice` into every config file and the release before refuses it (found by `TestConfigKeysAreTheOnesOfTheLastRelease`).
- The London block numbers of the Ethereum testnets (`087ed9c92`), `--calaveras` (`08ea52e77`), the CHT bump (`cdb9fefc4`), `build/ci.go`, travis, the Docker builder, `miner/stress`, `tests/fuzzers`, `cmd/faucet`'s flaky test change, the `catalyst` assembleBlock change (the package is not in go-smilo).
- `core/forkid` takes the fix `head >= fork` (go-ethereum's, a node exactly on a fork block); the new Ethereum London numbers are not in go-smilo's configs.
- Modules: `go.mod` moves go-ethereum, uint256, fastcache and snappy; `build/regression.mod` follows.

## Security

- Advisories of go-ethereum, by range, with 1.10.4 inside it: CVE-2021-41173 (a crash through a `snap/1` request, fixed upstream in 1.10.9), CVE-2022-29177 (fixed in 1.10.17), CVE-2023-40591 (fixed in 1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it. Do not rely on the `snap` protocol with untrusted peers.**
- CVE-2021-39137 does not apply (our precompile copies its input).
- **A change of consensus rules?** No: London is off, so no block replays differently. A node which switches London on in a config of its own forks away from every other node (and Berlin has to be on first): do not.

## Tests

- New, each shown to fail without its fix:
  - `core/genesis_basefee_test.go` `TestGenesisBaseFeeOnlyWithLondon`: no base fee in a genesis header without London, the given or the initial one with it. Fails with upstream's two lines (`developer genesis: base fee 1000000000 with London off`).
  - `core/state_processor_london_test.go` `TestStateProcessorLondonErrors`: the checks of a bad fee cap or tip (go-ethereum's `TestStateProcessorErrors` cases, on a config with London on and `IsGas`).
  - `accounts/abi/bind/transact_signer_test.go` `TestTransactWithoutLondonAsksTheGasPrice`: a node without `eth_maxPriorityFeePerGas`.
  - `eth/gasprice/gasprice_test.go` `TestIgnorePriceDefault`: unset, zero and negative give the default; a set one is kept.
  - `params/forks_inactive_test.go` (the Yolo test renamed): London and Berlin are off in every chain config and `IsLondon` is false far out.
- Existing tests which found faults of this step: `TestConfigKeysAreTheOnesOfTheLastRelease` (twice: `RPCGasCap` and `IgnorePrice`, both new keys), `TestRPCGasCap` (the 50 million default), the dev-mode check on the binary (above), `TestChainTxReorgs` and `TestEIP1559Transition` (gas is paid with SmiloPay: a balance of 1e6 coins).
- Adapted: go-ethereum's tests with London on run on a config with Berlin and London on (`eth/gasprice`, `core`, `consensus/misc`, `core/state_processor`); the gas limit tables use `params.MinGasLimit` (180 million) and its bound divisor; `core/forkid` uses go-smilo's hash for the Byzantium case; the bind, ethclient and graphql tests use prices of a chain without a base fee (`testGasPrice`); our `callmsg` helpers have `GasFeeCap` and `GasTipCap`.

## Checked

- Vet of all packages: no compile error.
- On the final tree (the one of the commit, rerun after each fix below): the unit tests of all packages (103 packages ok), the byzantine validator tests, the end to end tests, the end to end networks with the even validators on a binary built from the head of the pull request of 1.10.3 (`cdef1eb2d`) and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and all 42 Docker specs (16, 21 and 5): all exit 0. The new spec `SFS-10-01` (regression branch of the same name) passed against the image of this tree, run alone.
- **Faults found on the way, each fixed and each by a check which was not the unit tests on their own:**
  - The first unit runs failed in about a dozen packages (nil base fee in helpers, the `callmsg` helpers, `NewMessage` and `GenerateBadBlock` signatures, SmiloPay balances, the gas limit tables, a new config key, a test config without Berlin).
  - The binary check showed London **on** in a fresh `--dev` chain (`baseFeePerGas` in block 0, `eth_gasPrice` 1000000001): `core/genesis.go`, above.
  - The consensus `contract` group failed 5 tests with `net/http: nil Context`: `Transact` called `HeaderByNumber` with the context of the options, which a bound contract may leave nil. Fixed with `ensureContext`; the mock of `transact_signer_test.go` now refuses a nil context (two tests fail without the fix).
  - The config key test found `RPCGasCap` and `IgnorePrice` (above).
- Binaries of the pull request head of 1.10.3 and of this branch: config files load both ways (`--dev dumpconfig` of the new one has one more line, `UseLightweightKDF`, which the old one knows and reads), one `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line, `typeof shh` is `object`, the commands are the same, the flags differ by `--gpo.ignoreprice` (new) and `--override.berlin` to `--override.london`. On a `--dev` node: `eth.gasPrice` is 1 on both, `eth.maxPriorityFeePerGas` is 1 (undefined on the old one), no block has `baseFeePerGas`, `eth_sendTransaction` with `maxFeePerGas` is refused with the message above.
- Not run: London switched on in a network (no network has it; the unit tests run it), `eth_gasPrice` on a chain with priced transactions, a bound contract against a node of the release before (only the mock of `TestTransactWithoutLondonAsksTheGasPrice`), snap sync, `--override.london` itself, clef signing of a type 2 transaction (upstream's test data is in, clef has no tests here).
- Master was merged in after the merge of 1.10.3 (`24891d5c2`): it brings only the four test helpers which start the backend tests of the engines with an empty genesis allocation. Vet of `consensus` and the four packages were run again on the merged tree (`sport`, `sportdao`, `istanbul` 2.4 s, `tendermint` 15 s); the chain above ran on the tree before it.
