**TLDR:** go-ethereum 1.9.19, the twelfth step. The `node` package is rewritten: a node runs lifecycles registered on it, and GraphQL is served by the HTTP-RPC server. It touches how every service of go-smilo starts, and the consensus tests restart a node by making it again. No consensus rule changes.

## Behaviour which changes

- **GraphQL** is served by the HTTP-RPC server (`--graphql` needs `--http`), on its port, at `/graphql`. It had a server of its own, with `--graphql.addr` and `--graphql.port`. The two flags are still accepted, ignored, with a warning. Checked on binaries of `v1.9.17.0` and of this branch.
- **HTTP and websocket** can share a port. Checked: one port answered an HTTP request and a websocket handshake.
- **Config files** of earlier releases load. They hold `GraphQLHost` and `GraphQLPort`, which go-ethereum removed and we kept as keys which nothing reads. Without them the node stopped with `field 'GraphQLPort' is not defined`, for the files of every release since 1.9.7.
- **Transactions with the same gas price** are ordered by when they arrived at the node.
- The trie cache survives a restart: `--cache.trie.journal` (default `triecache` in the data directory), `--cache.trie.rejournal`. The defaults of the memory split are go-ethereum's: 154 MB of trie cache and 102 MB of snapshot cache.

## From go-ethereum

- The `node` package: `Lifecycle`, `RegisterLifecycle`, `RegisterAPIs`, `RegisterProtocols`, `RegisterHandler`. `ServiceContext`, `Register` and `Service` are gone. A node can not start again after it stopped.
- `eth`, `les`, whisper, ethstats and graphql start as lifecycles, and are given the node.
- Transactions which arrive at the same time are ordered by arrival (`c47052a58`, `298a19bbc`), the pool does not change the cached account sets (`b35e4fce9`).
- `core/vm` keeps jump destination analysis out of map lookups.
- ethstats: no concurrent writes to the websocket, old errors are overwritten, reads and writes have their own locks.
- p2p: UPnP requests are limited in number (`1d25039ff`).
- `geth import`, `export`, the preimage commands and `copydb` build a node without services (`4a04127ce`, `d21303f9d`), so they don't open the database a second time. Checked on binaries: export and import of a chain with blocks work, on `v1.9.18.0` as well.
- The announcements of transactions are capped (`5d4512b11`).
- The snapshot cache goes to the trie when snapshots are off (`68754f393`).
- Downloader: delivery times are saved on drops and timeouts, all timers can exit, eth62 is removed.
- `rpc.Client` has `SetHeader`. Clef and signer: EIP-712 `bytes` and a domain without chain id.
- `cmd/devp2p` prints the enode URL in `enrdump`.
- `-trimpath` for the executables of the build.

## Kept as go-smilo has it

- Our consensus engines take the chain in the header only methods of the interface, as go-ethereum's now do, and `consensus.ToChainReader` gives them the full chain which they need to read the state: every caller of ours is a full chain. `Finalize` and `Seal` keep the signatures of go-smilo.
- The miner, which is a generation behind: the refactor of `worker.go` is not taken.
- The plugin manager, the event multiplexer of go-smilo, the permission flag of the p2p server, the in-process ready event, `IsPermissionEnabled`, `GetNodeKey`, a node info with plugins, the rate limit of the in-process client: all written again on the new node.
- `les` and `light` are older than go-ethereum's, and the new LES fetcher is not taken. They start as lifecycles, and the light server is still held by `eth`.
- The checkpoints of Ethereum's networks, and the fork table of the test vectors.
- `p2p/testing`, which depended on `Service`, is removed as it is upstream.

## Faults of ours found

- The `GraphQLPort` key above.
- `--graphql.addr` and `--graphql.port` were refused as unknown flags by the first port of this step.

## Dependencies

- `go-ethereum` v1.9.19 is vendored, and `build/regression.mod` has it.

## Tests

- `cmd/geth/dev_test.go` `TestGraphQLLegacyFlags`: a command line with the old flags starts. It fails when the flags are refused.
- `cmd/geth/testdata/config-v*.toml` through `TestConfigOfEarlierRelease` found the config fault.
- `node/smilo_test.go`: the lifecycles are found by type, a node has a plugin manager which can be replaced and `admin.nodeInfo` tells about plugins, and the in-process server is reported as ready.
- The consensus test networks make a node again after a stop (`makePeer`, `makeValidator`), as a restart of the process does.
- Upstream's tests of the node, the ethstats service, GraphQL, whisper and the pool.

## Checked

- Unit tests of all packages (93 packages), the byzantine validator tests and the end to end tests (Tendermint, Sport lottery, the network flags). Two runs found faults, which are fixed above: the config keys, and two whisper tests which used the default port and data directory of a node while the packages ran at the same time (`address already in use`, and a data directory lock).
- The end to end networks again with the even validators on a binary of `v1.9.17.0` and the others on this branch. With a binary path which doesn't exist the test fails, so the old binary did run.
- `TestTendermintStartStopFPlusTwoNodes`, which stops and starts validators, so the node made again after a stop.
- All 42 Docker specs.
- Binaries of `v1.9.17.0` and of this branch: GraphQL is served on its own port by the first and by the HTTP-RPC port by the second. HTTP and websocket answered on one port.
- Not run: `les` (the light client) on a network, and a node with plugins or permissions enabled. Their tests of the new lifecycle are the unit tests above.
