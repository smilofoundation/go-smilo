**TLDR:** go-ethereum 1.9.16, the ninth step. The EVM moves to 256 bit numbers, the fee of a transaction sent through the node is capped, and a fault of ours with an external signer is fixed. It brings a security fault of go-ethereum 1.9.16 and 1.9.17 (CVE-2020-26242), which this pull request closes. No consensus rule changes.

## Security

- go-ethereum 1.9.16 brings `uint256` version 1.1.0, in which `MULMOD` with a modulus of 0 panics. A transaction with it stops every node which processes it (CVE-2020-26242, fixed in go-ethereum 1.9.18).
- This pull request uses `uint256` v1.1.1, which has the fix. `core/vm/mulmod_test.go` panics with v1.1.0 (`index out of range [-1]`) and passes with v1.1.1.
- Earlier releases are not affected: their EVM has no `uint256`.

## From go-ethereum

- The EVM computes with `uint256` instead of big integers, and the integer pool is gone. The results are the same.
- `--rpc.txfeecap` caps the fee of a transaction sent, signed or resent through the node. 1 coin by default, 0 is no cap. The message says "ether".
- `--rpc.gascap` is a number now.
- `--metrics.addr` and `--metrics.port` serve the metrics on an endpoint of their own.
- `geth import` exits with 1 if blocks failed.
- Tracing a reverted transaction returns its revert data. The struct logger includes the storage a transaction read.
- The transaction broadcast loop doesn't block the node when it fails.
- The freezer needs less memory. Downloader races and peer idleness are fixed.
- Whisper uses tickers instead of sleeps.
- `cmd/devp2p` has node key commands and the discv4 test suite.
- `cmd/utils` has one `GetPassPhrase` for `geth`, `clef` and `ethkey`.

## A fault of earlier releases

- A node with an external signer (`--signer`) has no keystore, and `personal.newAccount`, `importRawKey`, `unlockAccount` and `lockAccount` answered `method handler crashed`. The node went on running. They answer `local keystore not used` now. Checked on binaries of `v1.9.15.0` and of this branch.

## Kept as go-smilo has it

- Public or private state in the opcodes `BALANCE`, `EXTCODESIZE`, `EXTCODECOPY`, `SLOAD`, `SSTORE` and `SELFDESTRUCT`, the `IsPrivate` of calls and creates, and the error of a bad jump. All of them are written again on the new stack.
- No cap on the gas of `eth_call` and estimates by default. go-ethereum sets 25 million. Blocks of ours are set at 190 to 230 million gas.
- `accounts/abi` and the light client (`les`), with its light server test and the checkpoint oracle.
- The tool `evm t8n` is not taken: its expected state roots are Ethereum's, and ours differ with SmiloPay.
- The `go-smilo` snapshot account with SmiloPay, and the state selection of `getPrivateOrPublicStateDB`.

## Fixes taken from 1.9.17

- `4edbc1f2b`: the fee cap holds for `eth_signTransaction` and `eth_resend` too.
- `43e2e58cb`: a gas price of 2^64 or more was read as 0 by the funding check of an estimate, which was skipped, and the estimate failed with an error about the gas of a whole block. The second half of that commit (an allowance above 2^64) has no test of ours.

## Dependencies

- `go-ethereum` v1.9.16 is vendored. 1.9.16 needs what the vendored 1.9.15 lacks (`crypto.KeccakState`).
- `uint256` v1.1.1, `snappy`, `gopsutil` and `go-duktape` follow go-ethereum's go.mod.
- `.github/scripts/vendor-sync.py` brings a vendored module to a version, and prints no difference for the version it has already. `go mod vendor` is not used: it wants `go mod tidy` first, which moves the language version to 1.23 and changes about 100 lines of `go.mod`.
- `build/regression.mod` has the same bump, or the Docker specs don't compile.

## Config files

- The new key `RPCTxFeeCap` is written by `dumpconfig`. Config files of earlier releases load (`v1.9.15.0`'s is a test file now), and this release's don't load in earlier ones: `field 'RPCTxFeeCap' is not defined`.

## Tests

- `core/vm/private_state_test.go`: each opcode above acts on the private state of a private contract when public code runs. Fails with the public state.
- `core/vm/mulmod_test.go`: `MULMOD` and `ADDMOD` by 0 and with the largest values. Panics with `uint256` v1.1.0.
- `eth/rpc_caps_test.go`: the gas cap of calls and estimates (0 is no cap), the fee cap of send, sign and resend (0 is no cap), an estimate with a gas price of 2^64. Each fails without its guard.
- `internal/ethapi/keystore_test.go`: keystore calls without a keystore. Panics with the code of `v1.9.15.0`.
- `eth/gasprice/gasprice_test.go` is upstream's: a balance of 1e6 coins gives it the SmiloPay for its transactions.
- Docker spec SFS-09-01 (regression repository, branch of the same name): a transaction above the fee cap is refused.
- The Ethereum VM test vectors (`tests`) run the new EVM.

## Checked

- Unit tests of all packages, twice: the first run failed once, in `TestHTTPNodeRPC` of `p2p/simulations`, a 10 second timeout of a test which takes 20 ms. Its code is go-ethereum's. It passed 90 of 90 repeats, and the second run of everything was clean.
- The byzantine validator tests, the end to end tests (Tendermint, Sport lottery, the network flags), and `TestTendermintStartStopFPlusTwoNodes`.
- The end to end networks again with the even validators on a binary of `v1.9.15.0` and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs: 41 of the last release and SFS-09-01.
- Binaries of `v1.9.15.0` and of this branch: `personal.newAccount` and `importRawKey` with an external signer, a config file of `v1.9.15.0` loads here and this release's doesn't load there, `--metrics.addr` serves `/debug/metrics`.
- The new Go tests were run without their fix first, and fail. The Docker spec was not.
