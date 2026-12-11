**TLDR:** go-ethereum 1.10.9, the twenty-eighth step: 76 upstream commits, 294 files. It has the fix of CVE-2021-41173 (a crash through a `snap/1` request). **`eth/65` is gone: a node serves `eth/66` only, so a peer below `v1.10.0.0` cannot connect.** Traces have no memory output by default, the RPC field `miner` of a block is the header's coinbase again (1.10.8 changed it, upstream took that back), the EVM traces call frames (`CaptureEnter`/`CaptureExit`), and a full tx pool refuses too many replacements between two reorgs. go-smilo's account type moved to `core/types` (`types.StateAccount`, six fields, `state.Account` is an alias): the state roots are the same. **Not taken:** the wallet backend refactor (`#23019`), the duplicated `les` downloader and fetcher, the `debug.stacks` filter, `debug_intermediateRoots`, the removal of the legacy `--rpc*` and debug flags, the `evm t8n` tool. No change of the config file, the commands or the flags (compared on both binaries). No change of the database format.

## Behaviour which changes

- **CVE-2021-41173** (`3a6fe69f2`, `#23657`): a `snap/1` request for a trie node of an empty trie, or for the storage of an account which does not exist, dereferenced a nil. Both guards are in (`eth/protocols/snap/handler.go`, `trie/trie.go`). Upstream has no test: `TestTryGetNodeOfAnEmptyTrie` is ours and panics on the trie of 1.10.8.
- **`eth/65` is dropped** (`0db0b2775`): `ProtocolVersions` is `{ETH66}`. Releases from `v1.10.0.0` speak `eth/66` (checked in their tags), so they connect; **older ones (`v1.9.x`, which have `eth/65` at best) can not**. `les` registers `66` now, as the downloader of go-ethereum needs `ETH66`. The end to end networks with the old binary of 1.10.8 on the even validators and this branch on the others pass.
- **Traces**:
  - `debug_trace*` have no memory output by default (`b8d7c662c`, `#23558`); `{enableMemory: true}` turns it on. Checked on a `--dev` node with a transaction which writes memory: 1.10.8 prints the memory of every step, this branch prints none, and `enableMemory` prints it. `evm`'s `--nomemory` is true by default now (`--nomemory=false` prints memory).
  - The EVM traces call frames (`401354976`, `#23087`): `vm.Tracer` has `CaptureEnter` and `CaptureExit`, `evm.create` takes the opcode (`CREATE` or `CREATE2`), and a `SELFDESTRUCT` is reported as a frame. **Go code outside this repository which implements `vm.Tracer` has to add the two methods.** The old JS call tracer and 4byte tracer stay as `call_tracer_legacy` and `4byte_tracer_legacy`, the new ones use the frames (`#23622`). The tests of upstream for both are in.
  - Unsynchronised writes to the trie database in the tracers are gone (`3531ca224`), and a trace which is aborted stops the EVM (`7ada89d4e`).
- **`miner` in the RPC output of a block** is the header's coinbase again (`62ad17fb0` takes `#23312` back, which 1.10.8 took). On a `--dev` chain it is the zero address as in 1.10.7.0 (checked: 1.10.8 shows the signer, this branch the zero address).
- **Tx pool** (`d705f5a55`, `#23095`; `067084fed`): when the pool is full, a replacement is refused with `ErrTxPoolOverflow` after more than a quarter of `GlobalSlots` were dropped since the last reorg; new metrics `txpool/throttle`, `txpool/reorgtime`, `txpool/dropbetweenreorg`. Race conditions of the pool are fixed. The tests of the pool pass with the changes of upstream's test file (`gasLimit` first for 64-bit alignment).
- **State account** (`443afc975`, `#23567`): `core/types.StateAccount` holds the account and `state.Account` is an alias of it. **go-smilo's account has six fields (Nonce, Balance, SmiloPay, BlockNumber, Root, CodeHash), upstream's four**, so `core/types/state_account.go` is ours: the encoding and the state roots are the same (`core/state/state_roots_test.go` and the end to end networks pass). `core/state` has the metrics of upstream (`#23433`).
- **`abi`**:
  - `#23573` writes a single tuple into the first field of the struct you give it. Our calls into the Autonity contract (`dumpEconomicMetrics`) give a struct of the tuple's own fields, and the first run of the unit tests failed on that (`TestDefaultContractBindings`). `Arguments.unpackAtomic` tries the tuple's own fields first, on a copy, and the wrapper after it. `TestUnpackSingleTupleIntoItsOwnStructOrAWrapper` fails without it, and upstream's `TestNewSingleStructArgument` binding test passes.
  - `bind.NewKeyedTransactorWithChainID` (upstream since 1.9) is new in our `accounts/abi/bind`; `TestKeyedTransactorWithChainID`. Events: the signature is checked before parsing (`#23230`).
- **RPC and API**:
  - `ethapi.Backend` has `SyncProgress()` where it had `Downloader()` (code outside this repository which implements it has to follow). `personal_sendTransaction` takes `input` as well as `data` (checked with `personal.sendTransaction` on the new binary). `rpc.BlockNumber` marshals as text, and a websocket sets a deadline for the pong. The scheme of a websocket or IPC connection is set.
  - `clique` no longer panics on zero-length extra data (`#23538`).
- **Faster and smaller**: the freezer writes in batches (`#23462`), the freezer table and receipts for log filtering do less work (`#23147`; go-smilo's `GetLogs` keeps its own receipts loop), `rlp` encodes slices faster, the ENR sequence starts at a timestamp (`#19903`), the vendored `bn256` fixes in-place addition and unmarshalling (`#23419`; only upstream's test of it was run).
- **`core/blockchain.go`**: `updateHead` holds the chain mutex and the legacy snapshot journal test flag is gone (`terminateInsert`, `writeLegacyJournal`). `core/genesis.go` refuses a Clique genesis without signers.
- `geth version` shows `1.10.9.0` and `GETH Version: 1.10.9-stable`. **`build/regression.mod` pins go-ethereum 1.10.9** (the 1.10.8 step left it at 1.10.7); it also takes the module versions which go-ethereum 1.10.9 asks for (it is used by the Docker specs only).

## Security

- **This release fixes CVE-2021-41173.** Advisories with a later fix: CVE-2022-29177 (1.10.17), CVE-2023-40591 (1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- **The wallet backend refactor** (`108eec3fe`, `#23019`): the node no longer depends on the wallet packages, and `accounts.Manager` takes its backends differently. go-smilo's `accounts/manager.go`, `cmd/geth/accountcmd.go`, `cmd/geth/config.go`, `node/node.go` and `node/config.go` stay as they were.
- **`les` downloader and fetcher copies** (`9e17648d8`): a second copy of two packages for a refactor which go-smilo does not follow. `les` keeps the shared downloader.
- **`debug.stacks` with a filter** (`e28f713ad`, needs the `bexpr` library) and **`debug_intermediateRoots`** (`ab2caaee1`): go-smilo's debug API is `eth/api_tracer.go`, not upstream's `eth/tracers/api.go`, so the method has no server here. The console entry came with the merge and called a method which does not exist: **found by calling it on the binary, and removed** (`internal/web3ext/web3ext.go` is back to its text of 1.10.8).
- **The removal of the legacy flags** (`9a0df80bb`, `ca5bc676d`): `--rpc`, `--rpcport`, `--rpcaddr`, `--rpccorsdomain`, `--rpcapi`, `--rpcvhosts` and the deprecated debug flags stay as deprecated aliases. The merge had taken our handling of the `--rpc*` flags out (`setHTTP`): the flags parsed and did nothing. **Found by starting the node with them** and restored; `TestLegacyRPCFlagsStillSetTheHTTPConfig` fails without it (`host "10.1.2.3" port 0`).
- The `evm t8n` tool, its tests and its testdata, `docs/postmortems`, the README, the Docker, appveyor and golangci changes, and the reference tests (a submodule).

## Tests

- New, each shown to fail without its fix:
  - `trie/trie_test.go` `TestTryGetNodeOfAnEmptyTrie` (nil pointer panic without the guard).
  - `accounts/abi/unpack_test.go` `TestUnpackSingleTupleIntoItsOwnStructOrAWrapper` (`cannot unmarshal ... in to *big.Int` without the first attempt).
  - `cmd/utils/legacyrpc_test.go` `TestLegacyRPCFlagsStillSetTheHTTPConfig`.
  - `accounts/abi/bind/transact_signer_test.go` `TestKeyedTransactorWithChainID`.
- Adapted to go-smilo, not removed:
  - The trie tests encode their accounts with a four-field type of their own, since the hashes they expect are Ethereum's (`ethereumAccount` in `trie/trie_test.go`).
  - `TestDefaultGenesisBlock` checks the mainnet and testnet hashes and no longer those of Rinkeby and Goerli (their allocations have another state root with our account).
  - The call tracer tests give the sender its SmiloPay (gas is paid with it) and the fixtures carry go-smilo's `invalid jump destination (PUSH1) 2`.
  - `core/vm/runtime` tests pass the private flag, the binding test uses `NewKeyedTransactor`.
- Found by comparing the binaries and the merge's removed lines, not by the unit tests: the legacy `--rpc*` handling and the `debug_intermediateRoots` entry above.

## Checked

- Vet of all packages: no compile error.
- On the tree before the last edits: the unit tests of all packages, the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the 1.10.8 binary and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and the three Docker spec packages (`functional`, `smilo/functional`, `tendermint/functional`): all exit 0. After it: three small changes (the console entry of `intermediateRoots` and of the `debug.stacks` filter removed, `evm`'s `--nomemory` default, a new trie test, the docs): the packages they touch were tested again, and CI runs everything.
- Binaries of the merge commit of 1.10.8 and of this branch: config files load both ways with no new key, a `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line (the old binary reads what the new wrote), the commands (0 differences) and the 184 flags are the same, `typeof shh` is `object`, a transaction, `eth_feeHistory`, call tracer and `personal_sendTransaction` with `input` work, `--rpc --rpcport` serves HTTP and logs the deprecation, the console methods with parameters which the node does not serve (22: the BFT engines' `istanbul_`, `smilobft_` and `tendermint_`, the `les` server, `ethash_`, `admin_reloadPlugin`, `admin_sleepBlocks`, `eth_submitTransaction`, `debug_freezeClient`, called over HTTP without arguments) are the same 22 on both binaries.
- Not run: `eth/66` against a node of another client, the tx pool refusal on a full pool by hand (the unit tests of the pool cover it), call tracing of `SELFDESTRUCT` on a live node.
