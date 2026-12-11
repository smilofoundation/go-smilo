**TLDR:** go-ethereum 1.9.22, the fifteenth step. RLPx moves into its own package, the downloader moves its fast sync pivot while it syncs, `eth_estimateGas` takes the block to estimate on, and the trie has range proofs. The light server's client pool rewrite and the miner's channel loop are not taken: `les` and the miner stay a generation behind. Whisper stays. No consensus rule changes, no database format change.

## Behaviour which changes

- `eth_estimateGas` takes an optional block, by number or by hash, and uses the pending block when there is none (`#21545`, with a nil dereference fix in `#21601`). `eth.estimateGas(args, block)` has the argument in the console.
- The gas price oracle has a cap you can set: `--gpo.maxprice`, default 500 gwei, which is the constant it was before (`#21531`). The config file has a new key, `GPO.MaxPrice`: this release loads the config files of earlier releases, and earlier releases refuse this release's (`field 'MaxPrice' is not defined in gasprice.Config`). Checked on binaries of `v1.9.20.0` and of this branch.
- Fast sync moves its pivot while it is syncing, not only at the start (`fb835c024`, by its title and its tests), and a light sync is only rolled back when the node is not fully validating (`367f12f73`).
- The call tracer reports the value of a self destruct (`#21549`).
- `ethclient` has `BlockNumber` (`#21500`, `#21565`).
- A stored chain config with Constantinople and no Petersburg accepts a Petersburg block equal to the Constantinople block, whatever the head, where it asked for a rewind (`#21473`). Any other Petersburg block in the past is still refused.
- `geth inspect` shows more counters, with percentages (`#21495`).

## From go-ethereum

- `p2p/rlpx` is its own package, and `p2p/transport.go` is the transport of the server (`#21464`). The vendored `p2p` of go-ethereum needs `p2p/rlpx` too: it is in `vendor/modules.txt`.
- The trie proves ranges: range proofs, empty ranges, and gaps in the test (`#21199`, `#21250`, `#21484`).
- Transaction lookup indexes are written and deleted in one place of `core/rawdb` (`#21480`).
- The precompile test vectors carry the gas they expect, and the benchmarks don't overflow (`#21530`).
- `cmd/devp2p` has the `eth` protocol test suite and the `rlpx` commands. `cmd/clef` and `cmd/geth` share `SplitAndTrim` (`#21579`). `mobile` has a better API for java users (`#21580`).
- `forkid.NewID` takes the chain config, the genesis hash and the head: the wrapper which took a chain is gone. Our callers (`eth/handler.go`, `eth/discovery.go`) follow.
- The vendored go-ethereum is v1.9.22. `go.mod` keeps `golang/protobuf` as it was.

## Kept as go-smilo has it

- `les` and `light`. Upstream rewrites the client pool of the light server (`#21236`) on `p2p/nodestate` and a new `les/lespay`, none of which is taken: those directories would not build without the rest. Nodes started with `--light.serve` are as before.
- The miner. `#21536` rewrites its update loop with channels and `#21547` mends what that broke: our miner has the older atomics, which have neither the fault nor the fix.
- The permissioned test transport (`p2p/server_transport.go`), written again on the new `rlpxTransport`. `NewPeer` takes it.
- Our `syncWithPeerUntil` of the downloader (Raft's, which nothing calls any more) follows `fetchHead` and the new `processHeaders`, so that it builds.
- Whisper: go-ethereum removes it in 1.9.21, and the merge is made against 1.9.22 with the removing commits and the warning about whisper config (`d7f02b448`) reverted.
- The trusted checkpoints of Ethereum's networks, `accounts/abi`, `cmd/evm`.

## Not taken

- The `les` client pool and `lespay` (`#21236`, `#21571`), `p2p/nodestate` (`#21436`), the miner loop and its fix (`#21536`, `#21547`), the CHT updates (`b5d362b2b`), the documentation and naming changes of `accounts/abi` (`#21540`), and the Dockerfile.
- The fuzzer of the ABI package (`#21217`): it needs the module `gofuzz`, which is not vendored.

## Security

- No advisory of go-ethereum has 1.9.22 as its fix. By range, 1.9.22 is still inside CVE-2020-26264 (a client crashes a LES server, fixed in 1.9.25; only with `--light.serve`), CVE-2020-26240 (Ethash DAG, miners only) and CVE-2020-28362 (a flaw of Go before 1.15.5: our builds use 1.25 and 1.26). The first one is checked in the 1.9.25 step.

## Tests

- `eth/estimate_block_test.go` `TestEstimateGasOnABlock`: an estimate on latest, the genesis, a block number and two hashes, and an error for a block which is not there. Panics when the parameter is ignored (the pending block has no miner in the test).
- Upstream's: the rlpx package and the transport, the trie range proofs, the downloader with the dynamic pivot, `forkid`, the chain config, the precompile vectors.

## Checked

- Unit tests of all packages (94 packages), the byzantine validator tests and the end to end tests (Tendermint, Sport lottery, the network flags). The first chain stopped at its first step: two test files of `p2p` did not build (an unused import of mine and a missing one), which `go build` does not show and `go vet` does. Both are fixed, and the whole chain was run again from the start, with all steps at exit 0.
- `TestTendermintStartStopFPlusTwoNodes`.
- The end to end networks again with the even validators on a binary built from the head of the 1.9.21 pull request and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- Binaries of `v1.9.20.0` and of this branch: the config file of the first loads in the second, and the second's does not load in the first (`field 'MaxPrice' is not defined in gasprice.Config`). `--gpo.maxprice` is in the help. `eth.estimateGas(args, block)` runs in the console of both and gives the same answer there, so the console can not tell the two apart: the Go test does.
- `TestEstimateGasOnABlock` was run without its parameter first, and panics.
- Not run: the dynamic pivot on a real network (only upstream's downloader tests), a `--light.serve` node, and `syncWithPeerUntil` (it has no caller). The `rlpx` transport is run by the unit tests, the end to end networks and the Docker specs.
