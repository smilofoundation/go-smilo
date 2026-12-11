**TLDR:** go-ethereum 1.9.18, the eleventh step. A rewrite of the downloader's queue, a fix of the transaction pool's eviction of queued transactions, and `--dev` which works with an account of the keystore. No consensus rule changes.

## From go-ethereum

- The downloader's queue is rewritten around a result store (`eth/downloader/resultstore.go`).
- Queued transactions are no longer evicted at each tick when nothing was promoted: the pool keeps a heartbeat per account which moves on promotion, and counts evictions (`txpool/queued/eviction`).
- `--dev` takes `--password` and `--miner.etherbase`, and an existing keystore account. A restart of a persistent `--dev` chain reuses its genesis, which ours did already.
- `eth_getLogs` and filters through `ethclient` send a negative block number as `"pending"`.
- Operations of the EVM are kept as pointers in the jump table, which saves a copy at each lookup.
- The whisper tests report their errors better. `mobile` builds again on iOS.

## Kept as go-smilo has it

- The trusted checkpoints of Ethereum's networks (`params/config.go`): the four conflicts are ours.
- `les` and `light`: the client pool option `les.connectedBias` and the other changes of `les` are not taken.
- The `IsPrivate` of the jump table's operations, and the snapshot account with SmiloPay.

## Security

- `uint256` v1.1.1 is what go-ethereum 1.9.18 adopts, fixing CVE-2020-26242. We have it since 1.9.16. Nothing changes.

## Dependencies

- `go-ethereum` v1.9.18 is vendored (`vendor-sync.py`: the files of `params`), and `build/regression.mod` has it too.

## Tests

- `cmd/geth/dev_test.go`: `--dev` with a keystore account and its password. It fails on the code of `v1.9.17.0` with `could not decrypt key with given password`.
- Upstream's tests of the new queue (`queue_test.go`, `peer_test.go`), of the pool, of `ethclient`.
- `TestByzantineAlwaysRoundChange` of the byzantine validator tests failed once, 0.01 s into a run after the unit tests, with "the faulty node asked for no round change". It checked the count of the faulty node's round change requests as soon as the other nodes had committed, and the faulty node may send it after that. It now waits up to 5 seconds for it, as `TestByzantineAlwaysPropose` does. **The failure was not reproduced**: 20 runs on this branch and 20 on the code of `v1.9.17.0`, and 60 runs under CPU load, all passed. The race is read from the test.

## Checked

- Unit tests of all packages (93 packages), the end to end tests (Tendermint, Sport lottery, the network flags) and `TestTendermintStartStopFPlusTwoNodes`.
- The byzantine validator tests, after the test above was changed: they passed. Before it, one test failed once, see above.
- The end to end networks again with the even validators on a binary of `v1.9.17.0` and the others on this branch. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- Binaries of `v1.9.17.0` and of this branch: `--dev` with an existing keystore account and its password stops with `could not decrypt key with given password` on the first and uses the account on the second. A persistent `--dev` chain restarts with its blocks on both.
