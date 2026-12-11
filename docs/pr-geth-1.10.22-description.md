# Update go-smilo to go-ethereum 1.10.22

**TLDR:** go-ethereum 1.10.22 (61 commits, 231 files): the trie commit and the preimage store are reworked, the log filters get a cache of the logs of the last blocks, new data directories keep the chain freezer one folder deeper, and the JavaScript tracers get a `setup` function. **It changes no rule of any chain and no database format a release before can not read: a data directory goes old -> new -> old -> new. Two config keys are new (`FilterLogCacheSize`, `ReadHeaderTimeout`): a config file written by this release is refused by the release before.**

## What changes

- **Trie commit** (`8b53b92eb`, #25320): `Trie.Commit(collectLeaf)` returns the changed nodes and writes nothing; they go into the trie database with `Database.Update`. `trie.NewStateTrie` is `NewSecure`, `TryDeleteAccount` is new (`6da5c1644`), and the decoding of nodes is faster (`a1b889238`). The state, the snapshot and the proof code are changed with it; ours keeps its private state (the vault) beside the public one.
- **Preimage store** (`9d76a9b94`, #25287): the preimages live in the trie database, are flushed when the chain closes (`12185e40e`) and for the accounts of the genesis state (`23ac8df15`; ours is `Genesis.toBlock`).
- **Log filters with a cache** (`36874b63a`, #25459): `FilterSystem` keeps the logs of the last `--cache.blocklogs` blocks (default 32; config key `Eth.FilterLogCacheSize`). The filter API is registered by `cmd/utils` (`RegisterFilterAPI`) for the full and the light node, as upstream does; `eth` and `les` no longer register one. The private bloom check which `unindexedLogs` had was never reached (`blockLogs` checked the public bloom again): upstream's structure is taken whole.
- **Chain freezer one folder deeper** (`e44d6551c`, #25487): the tables of a new data directory are in `ancient/chain`; a directory which has `ancient` with tables in it keeps them there (the legacy path is found and logged). `datadir.ancient` names the root of the ancient data.
- **JS tracers** (`86de2e516`, #25430 and the `setup` function): the tracer gets its config as JSON in an optional `setup(cfg)` (the duktape tracer of go-smilo is changed to do it), `callTracer` has `onlyTopCall`, `TraceConfig` has `TracerConfig`.
- **Transaction arguments:** the fee defaults are in `setFeeDefaults` (`0be9d76e3`, #25197) and ours keeps the 90000 gas default of Quorum and the private transaction arguments.
- **`node.HTTPTimeouts.ReadHeaderTimeout`** (`9244f87dc`, default 30 s; config key) for the HTTP servers.
- **Smaller:** the tx journal is opened atomically (`a50c006b4`), `ethclient.FeeHistory` (`9ad508018`; `FeeHistory` is added to the root package by hand), graphql embeds a `Resolver` (`f809cf6ea`), the downloader's peer set is unlocked on error (`656dc8cc0`), the `abi` error names the method (`366d2169f`), clef registers its rules API (`1a18c14c4`), the DAG temp files are removed (`6fdc61941`), typos, `eth/67` tests of `devp2p` (`d804a59ee`).

## Not taken, with the reason

- **The Merge:** `TerminalTotalDifficultyPassed` and its override (`6fd06ab07`, #24538), the mainnet and Goerli parameters (`c4ab7d229`, `0016eb7ee`), the beacon engine and catalyst fixes (`77308cd6f`, `377c7d799`, `f3549814a`, `ad7106dfc` and others), the JWT expiry (`f26b63089`): `params/config.go` stays whole, `--override.london` is the only override.
- **The new genesis API** (`a41ea8a97`, #25473: `ToBlock()` without a database, `deriveHash`, `flush`) and `calaverasAllocData` (`141cd4253`): go-smilo's genesis block deploys the contracts of the Tendermint chains into the state, so `Genesis.ToBlock(db)` stays; the accessors are renamed as upstream did (`ReadGenesisStateSpec`; the stored key is the same).
- **`applyTransaction` without the chain context** (`877ef7f09`, `c4cd632f4`): ours needs it (the private state), and `eth_createAccessList` changes (`948e08d55`): go-smilo has none.
- **Build and docs:** static linking (`c0cc6f636`), the Go 1.18.5 download (`93eabcaa4`), `puppeth` fixes (`1af9e4f34`, kept as it was).
- **`les` / `eth/fetcher`:** the fetcher change and its revert (`0ce494b60`, `02418c2fa`) cancel each other.

## Fixed here, found while merging

- `core/genesis.go` and four test files took clean hunks of upstream's new genesis API next to our own: they were restored whole and the renames applied (see the gotchas).
- The snapshot generator tests (old style, SmiloPay accounts) use a `commitTrie` helper for the new trie API.
- `TestFilters`, `TestEthClient` (the `FeeHistory` numbers are those of a chain without a base fee), `transaction_args_test.go` (the mock embeds go-smilo's `Backend`), and a `tracers.New` with the third argument.
- The duktape tracer's `setup` leaves nothing on its stack (the state object stays object #1): `TestSetupWithAReturnValueKeepsTheTracerWorking`.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package (the warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 126 packages pass and 55 have no test files. The first run failed in three packages (`TestConfigKeysAreTheOnesOfTheLastRelease`: the two new keys; `TestSetup` of the JS tracer: no `setup`; `TestEthClient`: the base fee), all fixed above, and the whole run was repeated.
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.21.0` and this binary (every second node old).
- Old and new binary compared: the flags of `--help` are the same (new: `--cache.blocklogs`), `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` differs only by the two new keys, the config file of the old binary loads here and the new one is refused by the old one, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- **The new layout of the freezer:** no test starts an old binary on a data directory which this release made with `ancient/chain` (a directory needs enough blocks for the freezer to start, and the local runs have a few); an old release is expected not to find the tables there.
- **The preimage rework** ran in the unit tests of `core`, `core/state`, `trie` and `cmd/geth`; no archive node with `--cache.preimages` was run for long.
- **The log cache** has the unit tests of upstream (`eth/filters`); `eth_getLogs` over a long range on a running chain was not measured.
