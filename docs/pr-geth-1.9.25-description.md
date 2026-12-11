**TLDR:** go-ethereum 1.9.25, the eighteenth step. It fixes a crash which any light client can send to a node started with `--light.serve` (CVE-2020-26264), splits the EVM context into a block part and a transaction part (go-smilo's public and private state follow), wraps the errors of the state transition with the account and the numbers, and adds the `Preimages` setting. Callers which compared those errors with `==` had to change: two of ours did. EIP-2565 (ModExp gas) is in the code and off in every precompile set. No consensus rule changes for any network of go-smilo, no database format change.

## Security

- **CVE-2020-26264** (a client crashes a light server, only with `--light.serve`): present in go-smilo. In the `GetProofsV2` handler of `les/handler.go`, `header` was declared inside the loop over the requests, while `lastBHash` and `root` are kept between them. A second request for the same block found `header` nil, and the warning for a missing account or trie dereferenced it: the goroutine panicked and the node stopped. Fixed as go-ethereum did (`bddd103a9`, `#21896`): `header` is kept with `root`. The test `TestGetProofsSameBlockMissingAccountLes2` and `Les3` send two requests for one block and an account which is not there. Without the fix the test panics (`les/handler.go:918`, nil pointer); with it the server answers with the proof of the first request.
- CVE-2020-26240 (Ethash DAG): fixed in 1.9.24. CVE-2020-28362 is a flaw of Go before 1.15.5: our CI builds with Go 1.26, our Docker images with 1.25.
- No advisory of go-ethereum has 1.9.25 in its vulnerable range.

## Behaviour which changes

- **EVM context** (`#21672`): `vm.Context` is `vm.BlockContext` (coinbase, number, time, gas limit, `GetHash`, `CanTransfer`, `Transfer`) and `vm.TxContext` (origin, gas price). `vm.NewEVM(blockCtx, txCtx, statedb, privateState, chainConfig, cfg)` keeps go-smilo's two states. Core, the engines, the tracers, `les`, `light`, the simulated backend, `cmd/geth` (retesteth) and the Autonity contract calls follow. `evm.Reset` is in, and does not touch our public and private state: nothing calls it, because go-smilo makes one EVM for each transaction (a comment says so).
- **Errors of the state transition are wrapped** (`#21869`): `nonce too low: address 0x.., tx: 0 state: 1`, `intrinsic gas too low: have 20000, want 21000`, `insufficient funds for transfer: address 0x..`, and `could not apply tx 0 [0x..]: ...` for a block. The text of an RPC error changes, and callers must use `errors.Is`. Two of ours compared with `==` and are changed: `SimulatedBackend.EstimateGas` (the estimate of a contract deployment failed with `intrinsic gas too low`: `TestGolangBindings` showed it) and the miner's `switch err` on `ErrNonceTooLow` and `ErrNonceTooHigh` (no test: a too high nonce dropped the next transaction of the account to be tried, instead of skipping the account). go-smilo's `buyGas` checks SmiloPay before the balance, so `insufficient SmiloPay for gas * price` comes first, as before.
- **Preimages** (`#21402`): `Preimages` is in `eth.Config` and in the config file. `--cache.preimages` is on by default on the command line (go-ethereum 1.9.25 has it a `BoolTFlag`), `--cache.preimages=false` turns it off, and archive mode (`--gcmode archive`) forces it on. A node which a program builds from `eth.DefaultConfig` has it off. The new config key means that **older releases refuse the config file of this one** (see Checked). Private state tries follow the setting too.
- **Header import in batches** (`#21471`): `HeaderChain.InsertHeaderChain` writes a batch of headers at once, and the light chain sends one chain event, for the last header of the batch. `BlockChain.InsertHeaderChain` takes `mu` for the whole batch (before, for each header). `BlockChain.writeHeader` (no caller) is gone.
- **EIP-2565** (`#21607`): `bigModExp` has the new gas cost behind the `eip2565` field. It is `false` in all three precompile sets (Byzantium, Istanbul and YOLO v2), so the gas is as before. Upstream's vectors (`modexp_eip2565.json`) test it with the field on.
- **Ledger Live** (`#21757`): `accounts.DefaultIterator` and `LedgerLiveIterator` are in, and the signer (`signer/core/api.go`) lists accounts with them. go-smilo's derivation paths have coin type 20080914, so upstream's test (`TestHdPathIteration`) expects that and not 60. Not run with a Ledger.
- Smaller: the ws origin rules take wildcards (`#21481`), graphql answers 400 when the response has errors (`#21882`), `p2p` does not spin when it runs out of file handles (`#21878`), a deadlock in the discovery v5 dispatch (`#21858`), a crash for an invalid IP in the node database (`#21981`), the CPU stats panic of `metrics` (`#21864`), `trie.Config` for the database of tries, and `Hash` and `Address` print better (`#21834`).
- `--nodiscover` still switches off DNS discovery: `setupDiscovery()` no longer takes the p2p config, and the flag empties `DiscoveryURLs` (`#21906`).

## Kept as go-smilo has it

- `les` and `light`, a generation behind. Taken: the proof fix above, the header batches in `light/lightchain.go`, the `trie.Config` of the CHT indexers, and the new context API. Not taken: the fork id of `les` (`#21974`), the removal of untrusted header retrieval in the ODR (`#21907`), the `nodestate` deadlock (`#21927`), `les/utils` overflow protection (`#21839`) and the nodiscover fix of the client (`#21906`): go-smilo does not have those files.
- `accounts/abi/bind`: the signer on `TransactOpts` without the `types.Signer` (`#21356`) is not taken. `mobile/bind.go` and the checkpoint oracle test stay with the older `SignerFn`.
- The miner (`worker.go`) is ours, with the two `errors.Is` changes above.
- `cmd/geth/retesteth.go` stays (upstream removed it), ported to the new context.
- Whisper (go-ethereum removes it in 1.9.21): the merge is made against 1.9.25 with the removing commits reverted, and the two cosmetic commits which touch the same lines (`c92faee66`, `810f9e057`) reverted too.
- The trusted checkpoints (`#21941`) and the Go 1.15.6 build change.

## Not taken

- `geth version-check` (`#21859`, `#21798`, `#21977`): it asks `geth.ethereum.org` for the list of go-ethereum's vulnerabilities and verifies it with minisign (`go-minisign` is not vendored). The list is about go-ethereum's releases, not go-smilo's. `geth version-check` is not a command of go-smilo.
- The fuzzers (`tests/fuzzers`, `oss-fuzz.sh`: go-smilo does not have them, and they need modules which are not vendored), the Travis and issue template files, and the build files.

## Dependencies

- Vendored go-ethereum is v1.9.25. `go.mod` moves `go-ethereum` and `golang/protobuf` stays as it was (v1.4.2 is not taken, as in earlier steps). `golang/snappy` moves as go-ethereum's does. `build/regression.mod` follows.
- `github.com/orinocopay/go-etherutils` is removed from `vendor/`, `go.mod` and `build/regression.mod`. It was built against `bind.SignerFn` of go-ethereum, which `#21356` changed, and has had no release since 2018: its signer helpers stopped compiling. We used two functions (`StringToWei`, `WeiToString`, in the Sport, SportDAO and Istanbul engines, the SmiloPay test and `smiloutils`). They are in `cmn/etherutils` now, with their tests and the Apache 2.0 header.

## Tests

- `les/handler_test.go` `TestGetProofsSameBlockMissingAccountLes2` and `Les3` (above, panics without the fix).
- `core/state_transition_errors_test.go` `TestInsufficientFundsErrorNamesTheAccount`: an account which has SmiloPay and no balance gets `ErrInsufficientFunds` with the account and the amounts, and `errors.Is` matches it.
- `TestGolangBindings` found the `EstimateGas` fault (it failed with `intrinsic gas too low` before the change). The miner's `errors.Is` has no test.
- Upstream's, adapted: `TestStateProcessorErrors` (the transaction which asks for more gas than the block has uses go-smilo's genesis gas limit of 210 million, the balance case has the SmiloPay message), `TestHdPathIteration` (coin type 20080914), `TestEIP155Transition` (`errors.Is`), `runMinimalGeth` in `cmd/geth` (without `--ropsten`: go-smilo does not have the flag).
- Upstream's, as they are: the EVM and tracer tests with the two contexts, `core/headerchain_test.go`, the EIP-2565 vectors, the ws origin tests, discovery, the devp2p `eth` test suite with `large.go` and the transaction tests.

## Checked

- Unit tests of all packages needed two runs. The first run found four failures, all of them in the port and fixed here: `TestGolangBindings` (the `EstimateGas` comparison with `==`, above), `TestEIP155Transition` (compared the error with `!=`), `TestStateProcessorErrors` (go-ethereum's gas limit and message, above) and `TestHdPathIteration` (coin type 60). The first run of the end to end tests was stopped when a search found the same comparison in the miner; the whole chain was run again from the start on the final code: vet with no compile error, unit tests of all packages (97 ok), the byzantine validator tests, and the end to end tests (Tendermint, Sport lottery, the network flags), all at exit 0.
- `TestTendermintStartStopFPlusTwoNodes` (exit 0).
- The end to end networks again with the even validators on a binary built from the head of the 1.9.24 pull request (`0f9d9afc`, built from a clean worktree) and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails (`fork/exec does-not-exist: no such file or directory`), so the old binary did run.
- All 42 Docker specs (three suites).
- Binaries of the 1.9.24 head and of this branch:
  - config: this release loads the config file of the old one; the old one refuses this one's: `field 'Preimages' is not defined in eth.Config`.
  - one `--dev` data directory, old, new, old, new, a transfer made by each of the first two: the balances and blocks are the same in all four, and no upgrade line is logged.
  - `typeof shh` is `object`; `geth version-check` is `invalid command`.
  - preimages: with the default, `debug.preimage` finds the address after a clean restart of the node (the tries are written when it stops); with `--cache.preimages=false` it answers `unknown preimage`.
- The new LES test was run without the fix first, and panics (nil pointer at `les/handler.go:918`). `TestGolangBindings` failed before the `errors.Is` change.
- Not run: the LES server with a real light client (only the unit tests of `les` and `light`), the miner's error handling (no test: the change is the one of go-ethereum), `TestInsufficientFundsErrorNamesTheAccount` without the wrapping (the wrapping is go-ethereum's), EIP-2565 with the fork on (upstream's vectors only), a Ledger, an Ethash chain, and the ws origin wildcards beyond upstream's tests.
