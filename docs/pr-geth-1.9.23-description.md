**TLDR:** go-ethereum 1.9.23, the sixteenth step. Node discovery has a new wire protocol (v5.1), `DeriveSha` computes the roots with a stack trie, the bloom filters and the bloombits generator are faster, and the signer supports Gnosis Safe. go-ethereum renames the EIP-2200 gas constants: the values are the same, and a test pins them. Whisper stays, and so do `les`, the miner and `accounts/abi`. No consensus rule changes, no database format change.

## Behaviour which changes

- **Websocket**: the `Connection` header may hold several values, so a handshake with `Connection: keep-alive, Upgrade` is accepted (`#21646`). Checked on binaries of this branch and of the 1.9.22 branch: the old one answers 404 to it, the new one 101.
- **Discovery v5.1** (`#21647`): the experimental discovery v5 speaks the v5.1 wire protocol, in the new package `p2p/discover/v5wire`. It replaces `v5_encoding.go` and `v5_session.go`. It is not compatible with the v5 wire protocol of earlier releases, which only concerns nodes which use `--v5disc`.
- The signer (`clef`) supports Gnosis Safe transactions (`#21593`), and does not mix up a rejected request with one for which there are no accounts (`#21677`).
- `TxPool.addTxs` put the errors of the rejected transactions of one batch in the same slot (`nilSlot` was not advanced), so a later error overwrote an earlier one. A batch which has several errors reports each now (`#21683`).
- The snapshot generator stops when it meets a missing trie node, and does not go on (`a15d71a25`). See the tests.
- The web3 console has better `eth.getBlockByNumber`/`getBlockByHash` and a few other bindings (`#21608`, `#21639`). A flag name is fixed in `cmd/geth` and `cmd/utils` (`#21700`). Peer names in logs are truncated (`#21698`).

## From go-ethereum

- `DeriveSha` takes the hasher which computes the root, and go-ethereum passes a stack trie (`trie/stacktrie.go`, `#21407`, `#21643`, `#21699`, `#21692`, `#21351`). The roots are the same: our callers (the four engines, the miner snapshot, genesis, `les`) keep passing `new(trie.Trie)`, and the unit and end to end tests, which check roots, pass.
- Bloom filters and the bloombits generator are faster (`#21624`, `#21625`).
- The downloader caches the parent hash and has no data race around the ancient limit (`#21678`, `#21681`).
- `RWMutex` is `Mutex` where nothing takes the read lock (`#21622`), the markdown logger does not check its config twice (`#21655`), and the clique `calcDifficulty` is not exported (`#21619`).
- `cmd/devp2p` has the discovery v5 test suite and a better `eth` suite (`#21615`). `mobile` has a constructor for big integers (`#21597`). Several comment and flaky test fixes.
- The EIP-2200 constants have the names of the specification (`#21605`): `SstoreSetGasEIP2200`, `SstoreResetGasEIP2200`, `SstoreClearsScheduleRefundEIP2200` and `SloadGasEIP2200` replace the `Noop`, `Dirty`, `Init`, `Clean` and refund names. Every value is the same (checked: 800, 20000, 5000, 15000 and 2300, and the refunds 19200 and 4200 are the differences the specification gives). This is not a change of the gas rules.
- The vendored go-ethereum is v1.9.23. `go.mod` keeps `golang/protobuf` as it was.

## Kept as go-smilo has it

- Whisper: go-ethereum removes it in 1.9.21, and the merge is made against 1.9.23 with the removing commits and the warning about whisper config reverted.
- `les`, `light` and the miner. The two miner commits of this release (`#21701`, `#21707`) mend the channel loop which go-ethereum 1.9.21 put in: `#21701` says it fixes a regression of `7cf56d6f0`. Ours is the older loop, which unsubscribes after the first done event, and has neither the regression nor the fix.
- `accounts/abi`. Upstream's `Unpack`/`UnpackIntoInterface` rework (`#21091`) changes the API of the package, and the regenerated binding of the checkpoint oracle needs `abi.ConvertType`: the binding and its Solidity source stay as they were, as a pair.
- Our DNS discovery helper (an empty list of trees on purpose): the faucet's new call to go-ethereum's version is left out (`#21636`).
- The trusted checkpoints and the Goerli bootnodes (`#21706`, `#21659`).

## Not taken

- The CHT updates, the Goerli bootnodes, the Java doc jar build (`#21596`) and the faucet's DNS discovery.

## Security

- No advisory of go-ethereum has 1.9.23 as its fix. By range, 1.9.23 is still inside CVE-2020-26264 (a client crashes a LES server, fixed in 1.9.25; only with `--light.serve`), CVE-2020-26240 (Ethash DAG, miners only: fixed in 1.9.24) and CVE-2020-28362 (a flaw of Go before 1.15.5, fixed by the toolchain: our builds use 1.25 and 1.26). The next step, 1.9.24, brings the Ethash fix, and 1.9.25 the LES one.

## Tests

- `params/eip2200_test.go` `TestEIP2200Values`: the five constants and the two refunds. Fails when a value changes (run with a changed constant).
- `core/state/snapshot/generate_test.go`: upstream's three generator tests, which write down the hashes of the nodes of an account trie. An account of go-smilo also holds SmiloPay and a block number, so those hashes name nodes which are not there: one test panicked, and the one beside it deleted nothing and passed. They find the nodes by walking the tries now, and check that a node is on disk before they delete it. With the generator of 1.9.22 (without the fix) the account trie test fails.
- Upstream's: the stack trie and `DeriveSha`, the bloom filters, discovery v5 and `v5wire`, the websocket header check, the downloader, the signer and Gnosis Safe, the transaction pool.

## Checked

- Unit tests of all packages needed two runs. The first (95 packages ok) failed once, in the snapshot generator test described above (a panic in `TestGenerateMissingStorageTrie`: upstream's hashes, not ours). The test was changed and shown to fail without the generator fix, and the second run of all packages was clean (96 packages ok). The byzantine validator tests and the end to end tests passed in the first run, and the code they run was not changed by the test fix.
- `TestTendermintStartStopFPlusTwoNodes`.
- The end to end networks again with the even validators on a binary built from the head of the 1.9.22 pull request and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- Binaries of the 1.9.22 branch and of this one: a websocket handshake with `Connection: keep-alive, Upgrade` is refused (404) by the first and accepted (101) by the second. `admin.sleepBlocks(2)` works on both, so the fix of `#21629` is not shown.
- `TestEIP2200Values` was run with a changed constant first, and fails. The generator tests fail with the generator of 1.9.22.
- Not run: discovery v5.1 against another node (only upstream's tests of `v5wire` and the discovery v5 tests), the Gnosis Safe support of the signer beyond its unit tests, and `--v5disc` on a network.
