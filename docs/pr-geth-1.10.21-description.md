# Update go-smilo to go-ethereum 1.10.21

**TLDR:** go-ethereum 1.10.21 (66 commits, 191 files): the `safe` block tag, the snap sync port, the chain id check of the RPC, and a long list of small fixes. **It changes no rule of any chain, no database format and no flag or config key: the `--help` flags and the `dumpconfig` values of `--dev`, `--testnet`, `--rinkeby` and `--sport` are the same as in 1.10.20, and a data directory goes old -> new -> old -> new.**

## What changes

- **The `safe` block tag** (`c6dcd018d`): `rpc.SafeBlockNumber`, `BlockChain.CurrentSafeBlock` (upstream has it in `core/blockchain_reader.go`, which go-smilo does not have: it is next to `CurrentFinalizedBlock`), `debug_dumpBlock` and the backends answer for `safe` and `finalized`. Nothing sets the safe block on a go-smilo chain (it needs the engine API), so `eth_getBlockByNumber` answers `null` there, as it does for `finalized`. The `web3.js` of the console is not regenerated: `safe` is not a name there.
- **Snap sync port** (`1657e4393`, #24898): `trie/sync.go` and the snap handlers. Ours checks the trie database with `ReadTrieNode` (legacy storage of contract code), upstream with `HasTrieNode`: the same change, our check.
- **The RPC refuses a transaction whose `chainId` is not the node's** (`434ca026c`, `ae8ce7202`): `eth_sendTransaction` with another chain id is an error now; without a chain id it takes the node's.
- **No negative fee for simulated calls** (`1c9afc56a`): with `NoBaseFee` and no fee fields a call paid a negative tip to the block producer once London is on; ours is `StateTransition.effectiveTip` (London is off in every network of go-smilo, so no network is affected).
- **`BlockChain.ExportN` takes no lock** (`4766b1107`): a long export did not block the chain. A processor and a validator can be set from outside (`87bb5db67`, `e53719342`, for tests).
- **The RPC server stops its HTTP server with a time limit** (`d83951543`).
- **Command line:** `flags.Merge` groups the flags (`1ed8b7d24`), parsing fixes of `geth` and `devp2p` (`f6ac80c50`), `geth db get` and `delete` print no redundant `0x` (`a7d47ee77`)
- **Smaller:** `revertReasonTracer` (`3e759e28d`), canonical hashing of typed data and `int96`/`uint96` for the signer (`ba3919cac`, `55f914a1d`), `netrestrict` in the discv5 response handler (`a9ef135e2`), the simulated backend returns the hash of a new block from `Commit` (`5b5dfba70`), the base fee of the block overrides (`cb7f35996`), `abi` argument names do not clash with `range` (`e73e8bc70`), the pre-allocated map of the storage copy (`44893be0d`), typos and linters.

## Not taken, with the reason

- **The engine API and the Merge:** `authrpc` on by default (`3b2a6b34d`), bad blocks from the engine API (`f3af3fd8d`), the checks of `consensus/beacon` (`7217ef4c9`), the `ttd` warning (`b2be5f956`), `eth/catalyst`: go-smilo has none of them.
- **The parameters of Ethereum's networks:** Shanghai and Cancun blocks (`89b138cf2`), the Goerli and Sepolia terminal total difficulty and netsplit block (`1764f8f55`, `22d71afc9`), DNS discovery for Sepolia (`e66a538a3`), the message of the Merge config (`a22fb936b`): `params/config.go` and `params/bootnodes.go` stay as they were.
- **`cmd/puppeth`:** upstream deleted the export of non-geth genesis files (`b214c4995`); the files stay in go-smilo as they are (go-smilo's puppeth differs and has its own tests).
- The override flags of the Merge (`--override.terminaltotaldifficulty`, `applyOverrides`) are upstream's, go-smilo keeps `--override.london` only; `Version` is not removed from the API definitions (`0c6f81f88`: the field stays upstream too).

## Fixed here, found while merging

- The new case of `TestGolangBindings` (`RangeKeyword`) signs with a chain id which our simulated backend does not know: it uses the legacy transactor as the other cases do (the same as in 1.10.19).
- `TestCommitReturnValue` (the hash which `Commit` returns) uses `testGasPrice` and the private transaction argument of our `SendTransaction`.
- `SetupGenesisBlockWithOverride` (`core/genesis.go`) was left with a copy of upstream's `applyOverrides`, which uses two variables which go-smilo does not have: it is removed.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package (the warnings are those of `master`).
- Unit tests of every package except `consensus/test`: 125 packages pass and 55 have no test files; one failed, `TestGolangBindings` (the case above), and passes after the change (51 of 51 tests of the package).
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.20.0` and this binary (every second node old).
- Old and new binary compared: the flags of `--help` are the same, `dumpconfig` of `--dev`, `--testnet`, `--rinkeby` and `--sport` has the same values, the config files load both ways, a `--dev` data directory used old, new, old, new keeps its blocks and balances.
- Against a running `--dev` node: `eth_getBlockByNumber` with `safe` and `finalized` answers `null` and with `latest` a block; `eth_sendTransaction` with `chainId` 0x7 on a node of chain id 1337 is refused with "chainId does not match node's (have=7, want=1337)".
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- **The `safe` tag and the chain id check** have the unit tests of upstream (`internal/ethapi`, `eth`); no test of ours sends a transaction with a wrong chain id to a running node.
- **The snap sync port** ran in the unit tests of `core/state/snapshot`, `eth/protocols/snap` and `trie`; no sync of a real chain from a node of the old release.
