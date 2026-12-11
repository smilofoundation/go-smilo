# Update go-smilo to go-ethereum 1.10.21 to 1.10.26

**TLDR:** six go-ethereum releases in one pull request, each as a `vendor:` commit and a `go-ethereum <x>` commit with its tag on the second. 1.10.21 and 1.10.22 are the large ones (the `safe` block tag, the trie commit and preimage rework, the log filter cache, the chain freezer in a sub folder); 1.10.23 to 1.10.26 are small fixes (snap sync, graphql logs, RPC batches). **No rule of any chain changes and no database format changes in a way a release before can not read: a data directory goes old -> new -> old -> new at every step. Two config keys are new (1.10.22: `Eth.FilterLogCacheSize` and `Node.HTTPTimeouts.ReadHeaderTimeout`): a config file written by this release is refused by the release before.**

**Why one pull request:** every release needs about 55 minutes of `ci` before its merge and again after it, and merges go one at a time. The local verification (unit tests of every package, `make test-e2e`, a network of the old and the new binary together, the old and new data directory check) ran at the tip of 1.10.21, of 1.10.22 and of 1.10.26, and `ci` runs on the tip only. **The tags of 1.10.21 to 1.10.25 are put on their own commits inside this pull request, which `ci` did not run alone** (1.10.23, 1.10.24 and 1.10.25 had the tests of the packages they touch, run at their commit).

## go-ethereum 1.10.21

go-ethereum 1.10.21 (66 commits, 191 files): the `safe` block tag, the snap sync port, the chain id check of the RPC, and a long list of small fixes. It changes no rule of any chain, no database format and no flag or config key: the `--help` flags and the `dumpconfig` values of `--dev`, `--testnet`, `--rinkeby` and `--sport` are the same as in 1.10.20, and a data directory goes old -> new -> old -> new.

### What changes

- **The `safe` block tag** (`c6dcd018d`): `rpc.SafeBlockNumber`, `BlockChain.CurrentSafeBlock` (upstream has it in `core/blockchain_reader.go`, which go-smilo does not have: it is next to `CurrentFinalizedBlock`), `debug_dumpBlock` and the backends answer for `safe` and `finalized`. Nothing sets the safe block on a go-smilo chain (it needs the engine API), so `eth_getBlockByNumber` answers `null` there, as it does for `finalized`. The `web3.js` of the console is not regenerated: `safe` is not a name there.
- **Snap sync port** (`1657e4393`, #24898): `trie/sync.go` and the snap handlers. Ours checks the trie database with `ReadTrieNode` (legacy storage of contract code), upstream with `HasTrieNode`: the same change, our check.
- **The RPC refuses a transaction whose `chainId` is not the node's** (`434ca026c`, `ae8ce7202`): `eth_sendTransaction` with another chain id is an error now; without a chain id it takes the node's.
- **No negative fee for simulated calls** (`1c9afc56a`): with `NoBaseFee` and no fee fields a call paid a negative tip to the block producer once London is on; ours is `StateTransition.effectiveTip` (London is off in every network of go-smilo, so no network is affected).
- **`BlockChain.ExportN` takes no lock** (`4766b1107`): a long export did not block the chain. A processor and a validator can be set from outside (`87bb5db67`, `e53719342`, for tests).
- **The RPC server stops its HTTP server with a time limit** (`d83951543`).
- **Command line:** `flags.Merge` groups the flags (`1ed8b7d24`), parsing fixes of `geth` and `devp2p` (`f6ac80c50`), `geth db get` and `delete` print no redundant `0x` (`a7d47ee77`)
- **Smaller:** `revertReasonTracer` (`3e759e28d`), canonical hashing of typed data and `int96`/`uint96` for the signer (`ba3919cac`, `55f914a1d`), `netrestrict` in the discv5 response handler (`a9ef135e2`), the simulated backend returns the hash of a new block from `Commit` (`5b5dfba70`), the base fee of the block overrides (`cb7f35996`), `abi` argument names do not clash with `range` (`e73e8bc70`), the pre-allocated map of the storage copy (`44893be0d`), typos and linters.

### Not taken, with the reason

- **The engine API and the Merge:** `authrpc` on by default (`3b2a6b34d`), bad blocks from the engine API (`f3af3fd8d`), the checks of `consensus/beacon` (`7217ef4c9`), the `ttd` warning (`b2be5f956`), `eth/catalyst`: go-smilo has none of them.
- **The parameters of Ethereum's networks:** Shanghai and Cancun blocks (`89b138cf2`), the Goerli and Sepolia terminal total difficulty and netsplit block (`1764f8f55`, `22d71afc9`), DNS discovery for Sepolia (`e66a538a3`), the message of the Merge config (`a22fb936b`): `params/config.go` and `params/bootnodes.go` stay as they were.
- **`cmd/puppeth`:** upstream deleted the export of non-geth genesis files (`b214c4995`); the files stay in go-smilo as they are (go-smilo's puppeth differs and has its own tests).
- The override flags of the Merge (`--override.terminaltotaldifficulty`, `applyOverrides`) are upstream's, go-smilo keeps `--override.london` only; `Version` is not removed from the API definitions (`0c6f81f88`: the field stays upstream too).

### Fixed here, found while merging

- The new case of `TestGolangBindings` (`RangeKeyword`) signs with a chain id which our simulated backend does not know: it uses the legacy transactor as the other cases do (the same as in 1.10.19).
- `TestCommitReturnValue` (the hash which `Commit` returns) uses `testGasPrice` and the private transaction argument of our `SendTransaction`.
- `SetupGenesisBlockWithOverride` (`core/genesis.go`) was left with a copy of upstream's `applyOverrides`, which uses two variables which go-smilo does not have: it is removed.

### Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package (the warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 125 packages pass and 55 have no test files; one failed, `TestGolangBindings` (the case above), and passes after the change (51 of 51 tests of the package).
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.20.0` and this binary (every second node old).
- Old and new binary compared: the flags of `--help` are the same, `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` has the same values, the config files load both ways, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- Against a running `--dev` node: `eth_getBlockByNumber` with `safe` and `finalized` answers `null` and with `latest` a block; `eth_sendTransaction` with `chainId` 0x7 on a node of chain id 1337 is refused with "chainId does not match node's (have=7, want=1337)".
- The live Tendermint tests and the Docker specs run in `ci`.

### Not verified, said plainly

- **The `safe` tag and the chain id check** have the unit tests of upstream (`internal/ethapi`, `eth`); no test of ours sends a transaction with a wrong chain id to a running node.
- **The snap sync port** ran in the unit tests of `core/state/snapshot`, `eth/protocols/snap` and `trie`; no sync of a real chain from a node of the old release.

## go-ethereum 1.10.22

go-ethereum 1.10.22 (61 commits, 231 files): the trie commit and the preimage store are reworked, the log filters get a cache of the logs of the last blocks, new data directories keep the chain freezer one folder deeper, and the JavaScript tracers get a `setup` function. It changes no rule of any chain and no database format a release before can not read: a data directory goes old -> new -> old -> new. Two config keys are new (`FilterLogCacheSize`, `ReadHeaderTimeout`): a config file written by this release is refused by the release before.

### What changes

- **Trie commit** (`8b53b92eb`, #25320): `Trie.Commit(collectLeaf)` returns the changed nodes and writes nothing; they go into the trie database with `Database.Update`. `trie.NewStateTrie` is `NewSecure`, `TryDeleteAccount` is new (`6da5c1644`), and the decoding of nodes is faster (`a1b889238`). The state, the snapshot and the proof code are changed with it; ours keeps its private state (the vault) beside the public one.
- **Preimage store** (`9d76a9b94`, #25287): the preimages live in the trie database, are flushed when the chain closes (`12185e40e`) and for the accounts of the genesis state (`23ac8df15`; ours is `Genesis.toBlock`).
- **Log filters with a cache** (`36874b63a`, #25459): `FilterSystem` keeps the logs of the last `--cache.blocklogs` blocks (default 32; config key `Eth.FilterLogCacheSize`). The filter API is registered by `cmd/utils` (`RegisterFilterAPI`) for the full and the light node, as upstream does; `eth` and `les` no longer register one. The private bloom check which `unindexedLogs` had was never reached (`blockLogs` checked the public bloom again): upstream's structure is taken whole.
- **Chain freezer one folder deeper** (`e44d6551c`, #25487): the tables of a new data directory are in `ancient/chain`; a directory which has `ancient` with tables in it keeps them there (the legacy path is found and logged). `datadir.ancient` names the root of the ancient data.
- **JS tracers** (`86de2e516`, #25430 and the `setup` function): the tracer gets its config as JSON in an optional `setup(cfg)` (the duktape tracer of go-smilo is changed to do it), `callTracer` has `onlyTopCall`, `TraceConfig` has `TracerConfig`.
- **Transaction arguments:** the fee defaults are in `setFeeDefaults` (`0be9d76e3`, #25197) and ours keeps the 90000 gas default of Quorum and the private transaction arguments.
- **`node.HTTPTimeouts.ReadHeaderTimeout`** (`9244f87dc`, default 30 s; config key) for the HTTP servers.
- **Smaller:** the tx journal is opened atomically (`a50c006b4`), `ethclient.FeeHistory` (`9ad508018`; `FeeHistory` is added to the root package by hand), graphql embeds a `Resolver` (`f809cf6ea`), the downloader's peer set is unlocked on error (`656dc8cc0`), the `abi` error names the method (`366d2169f`), clef registers its rules API (`1a18c14c4`), the DAG temp files are removed (`6fdc61941`), typos, `eth/67` tests of `devp2p` (`d804a59ee`).

### Not taken, with the reason

- **The Merge:** `TerminalTotalDifficultyPassed` and its override (`6fd06ab07`, #24538), the mainnet and Goerli parameters (`c4ab7d229`, `0016eb7ee`), the beacon engine and catalyst fixes (`77308cd6f`, `377c7d799`, `f3549814a`, `ad7106dfc` and others), the JWT expiry (`f26b63089`): `params/config.go` stays whole, `--override.london` is the only override.
- **The new genesis API** (`a41ea8a97`, #25473: `ToBlock()` without a database, `deriveHash`, `flush`) and `calaverasAllocData` (`141cd4253`): go-smilo's genesis block deploys the contracts of the Tendermint chains into the state, so `Genesis.ToBlock(db)` stays; the accessors are renamed as upstream did (`ReadGenesisStateSpec`; the stored key is the same).
- **`applyTransaction` without the chain context** (`877ef7f09`, `c4cd632f4`): ours needs it (the private state), and `eth_createAccessList` changes (`948e08d55`): go-smilo has none.
- **Build and docs:** static linking (`c0cc6f636`), the Go 1.18.5 download (`93eabcaa4`), `puppeth` fixes (`1af9e4f34`, kept as it was).
- **`les` / `eth/fetcher`:** the fetcher change and its revert (`0ce494b60`, `02418c2fa`) cancel each other.

### Fixed here, found while merging

- `core/genesis.go` and four test files took clean hunks of upstream's new genesis API next to our own: they were restored whole and the renames applied (see the gotchas).
- The snapshot generator tests (old style, SmiloPay accounts) use a `commitTrie` helper for the new trie API.
- `TestFilters`, `TestEthClient` (the `FeeHistory` numbers are those of a chain without a base fee), `transaction_args_test.go` (the mock embeds go-smilo's `Backend`), and a `tracers.New` with the third argument.
- The duktape tracer's `setup` leaves nothing on its stack (the state object stays object #1): `TestSetupWithAReturnValueKeepsTheTracerWorking`.

### Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package (the warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 126 packages pass and 55 have no test files. The first run failed in three packages (`TestConfigKeysAreTheOnesOfTheLastRelease`: the two new keys; `TestSetup` of the JS tracer: no `setup`; `TestEthClient`: the base fee), all fixed above, and the whole run was repeated.
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.21.0` and this binary (every second node old).
- Old and new binary compared: the flags of `--help` are the same (new: `--cache.blocklogs`), `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` differs only by the two new keys, the config file of the old binary loads here and the new one is refused by the old one, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci`.

### Not verified, said plainly

- **The new layout of the freezer:** no test starts an old binary on a data directory which this release made with `ancient/chain` (a directory needs enough blocks for the freezer to start, and the local runs have a few); an old release is expected not to find the tables there.
- **The preimage rework** ran in the unit tests of `core`, `core/state`, `trie` and `cmd/geth`; no archive node with `--cache.preimages` was run for long.
- **The log cache** has the unit tests of upstream (`eth/filters`); `eth_getLogs` over a long range on a running chain was not measured.

## go-ethereum 1.10.23

7 commits, 6 files. `BlockChain.HasBlock` looks for the header first (`81bd99835`, #25578: a body without a header left by a racy rollback is not a block), the skeleton checks the header of the parent as well, the trie database flushes in the order which pruning needs (`5758d1fb1`, #25581; `trie/database.go`, with a test of upstream's), and the beacon consensus does not ignore errors (not ours). Checked: the unit tests of `core`, `trie`, `eth/downloader` and `params`.

## go-ethereum 1.10.24

3 commits, 4 files. **GraphQL returned all logs of a block for each transaction of it, and some of them twice** (`d0dc349fd` #25612 and `3b41be695` #25745: the logs of a transaction are selected by the index of the transaction). A test is new (`TestGraphQLTransactionLogs`, adapted from upstream's to the test of go-smilo: three transactions of one block, two logs each): **it fails with the code of 1.10.23 and passes with this one.** The graphql tests of upstream's file were restructured onto helpers which go-smilo's test does not have; ours keeps its own and gets the helper `newGQLService`.

## go-ethereum 1.10.25

2 commits, 2 files: the only change is `TerminalTotalDifficultyPassed = true` for mainnet (`8f61fc8b7`, the Merge). **Not taken** (go-smilo has no Merge): only the version moves.

## go-ethereum 1.10.26

7 commits, 8 files. The snap sync fixes: idle but busy peers (`85e469f78`), throttled trie heal requests when peers flood us (`937ea491f`), and the existence of the children of a trie node is checked concurrently for the heal (`a32e69a28`; ours keeps its check of legacy contract code with `ReadTrieNode`); a rare data race on the CHT challenge reply at shutdown (`99bbb3370`); the filter block is by reference (`27600a5b8`); a wrong length of an HTTP batch response is handled (`211dbb719`). Checked: the unit tests of `trie`, `eth/protocols/snap`, `eth/filters`, `eth/downloader`, `rpc` and `params`.

## Verified (all six)

- `go build` and `go vet` of every package; `go build -tags faulty ./cmd/geth` (the byzantine node of the regression specs) builds; the regression specs compile against the tree (with the change of the regression repository's pull request #13, which goes with 1.10.20).
- Unit tests of every package except `consensus/test` at the tip of 1.10.26: 126 packages pass, 55 have no test files (the first runs of 1.10.21 and 1.10.22 had failures which are fixed in their commits, see the sections above).
- `make test-e2e` at the tip of 1.10.21, 1.10.22 and 1.10.26: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass, and the same three pass in a network of the binary of the release before and this one (every second node old).
- Old and new binary compared at 1.10.21 and 1.10.22: the flags of `--help` are the same (1.10.22 adds `--cache.blocklogs`), `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` differs only by the two new keys of 1.10.22, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci` (on the tip).

## Not verified, said plainly

- The sections "Not verified" of 1.10.21 and 1.10.22 above hold. In addition: **the snap sync of 1.10.26 (throttling, idle peers) ran in the unit tests of upstream only**, no sync between nodes of different releases.
- 1.10.23 to 1.10.26 were not run through the e2e networks one by one, only at the tip.
