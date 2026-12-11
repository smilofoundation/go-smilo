# Update go-smilo to go-ethereum 1.10.20

**TLDR:** go-ethereum 1.10.20 (33 commits, 112 files) on go-smilo: the command line moves to `urfave/cli` v2, `--discovery.port`, the public/private split of the RPC API types goes, and `geth js` is gone. **It changes no rule of any chain and no database format: a data directory goes old -> new -> old -> new. Three things change for operators: a flag must now come before the arguments of a command, a config file written by this release is refused by the release before (new key `DiscAddr`), and `--dev` starts without peers and discovery.**

## What changes

- **`urfave/cli` v2** (`52ed3570c`): every flag is a pointer, commands are `*cli.Command`, the help comes from the `Category` of each flag (`cmd/geth/usage.go` is gone). The custom flags (`DirectoryFlag`, `BigFlag`, `TextMarshalerFlag`) moved to `internal/flags`. All commands of go-smilo (`cmd/geth`, `ethkey`, `extradata`, `smiloutils`, `devp2p`, `evm`, `p2psim`, `checkpoint-admin`, `clef`, `abigen`, `faucet`, `puppeth`) are converted.
- **A flag after the first argument is not read any more**, as in upstream: `geth attach --exec "eth.blockNumber" ipc:geth.ipc` works; `geth attach ipc:geth.ipc --exec ...` opens a console and ignores the flag; the same for `genAutonityKeys --writeaddress <file>` and `genNodeKey`. The tests and the data directory check use the new order. No script, guide or regression spec of this repository uses the old one (searched), but the guides of operators may.
- **`--discovery.port`** (`9a5c1000c`): the UDP port of discovery can differ from the TCP port; `p2p.Config.DiscAddr`. **The config file has a new key** `DiscAddr` under `Node.P2P` and `Node.ConsensusP2P`: a file written by `geth dumpconfig` of this release is refused by the release before ("field 'DiscAddr' is not defined"); the old files load here. `testdata/config-keys.txt` has the keys on purpose.
- **`--dev`** starts without peers and without discovery (`MaxPeers = 0`, `NoDiscovery`, `NoDial`, no listener): upstream's change of the dev mode. The other network flags have the same `dumpconfig` values as before (except the new key).
- **The bootnodes of the config file** are no longer replaced by the defaults of a network flag (`9ecf8a97a`).
- **`public` is removed from `rpc.API`** (`119f95568`, `10dc5dce0`): `PublicEthereumAPI` and `PrivateMinerAPI` and the others became one type each (`EthereumAPI`, `MinerAPI`, `DebugAPI`...); the services of go-smilo (`aut`, the vault API, `debug_dumpBlock` with the private state) are renamed with them. `RegisterApis` has no `exposeAll` argument. The API methods and namespaces are the same as before: only the Go types changed.
- **`eth_chainId` always answers** (`647c6f2db`, `3e693e1ef`): the chain id of the config, whether the head is past the EIP-155 block or not. Before, it was an error ("chain not synced beyond EIP-155 replay-protection fork block") on a node whose head was before that block; a client which relied on the error sees a number now.
- **`geth js` is removed** (`f20a56926`); the command stays in the list as deprecated and says what to use (`console --exec`, `attach --exec`). **`personal_signAndSendTransaction`, the deprecated name of `personal_sendTransaction`, is removed** (`d39f0cce7`).
- **Smaller:** `trie` cleaner size accounting (`241dd2730`), faster goja buffer conversion (`6135c688b`, the vendored goja stays at `20220405`), the typos and the `StorageSize` test.

## Not taken, with the reason

- **Sepolia:** its terminal total difficulty (`1438e7c32`) and the faucet's `--sepolia` (`ad15050c7`; go-smilo has no Sepolia genesis: the faucet loses the flag which upstream's conversion would have kept).
- **The engine API and the beacon test** (`d12b1a91c`, `7c7cd410d`: `eth/catalyst`, the miner's retrieval of the mining state), as in 1.10.19.
- **`goleveldb` upgrade** (`0f044f343`), the golangci-lint and `.deb` completion files (`63b2d49b5`, `ea0bf0854`, `75ebeb7fe`), the jwt test timing (`21129ec83`): build or test infrastructure of upstream's which go-smilo does not use.

## Fixed here, found while merging

- **`BigFlag` kept its default** (it was lost in 1.10.18 and fixed there): the new `BigFlag.Apply` parses into a copy, so the declared default of `--minblocksemptymining` stays; its test applies the same flag twice.
- `cli` v2.10.2 needs language level 1.18: `vendor/modules.txt` says `## explicit; go 1.18` for it, or the module fails to build at our level (1.17).
- The vault API and `debug_dumpBlock` (private state) of go-smilo kept their parameters while the types were renamed.

## Verified

Local, on the tree of the branch:

- `go build` and `go vet` of every package.
- Unit tests of every package except `consensus/test`: the failures of the first run (`cmd/geth`: `js` command, `DiscAddr` key, flag order in three tests; `internal/flags`: BigFlag default) are fixed and the packages of `cmd`, `internal`, `p2p`, `eth`, `node` and `console` pass again; `p2p/discover` `TestUDPv5_lookupE2E` (a timing test of upstream's) failed once in the full run and passed three of three on its own.
- `make test-e2e`: `TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions` pass; the same three pass in a network of `v1.10.19.0` and this binary (every second node old).
- Old and new binary compared: all flags of `--help` of the old binary exist here (new in the list: `--discovery.port`, and flags which the help of v2 now lists, such as the deprecated `--etherbase` and `--gasprice`), `dumpconfig` of `--testnet`, `--rinkeby` and `--sport` differs only by `DiscAddr`, `--dev` also by the changes above, the config file of the old binary loads here and the new one is refused by the old one (as said above), a `--dev` data directory used old, new, old, new keeps its blocks and balances (`attach --exec` with the flag first).
- The live Tendermint tests and the Docker specs run in `ci`.

## Not verified, said plainly

- **A flag after an argument in the guides of operators:** only this repository was searched.
- **`geth clef`, `devp2p`, `evm`, `p2psim`, `puppeth` and `checkpoint-admin` start and have help,** and their unit tests pass; none was run against a live network or file.
- **Tendermint consensus tests** run in `ci`, not locally.
