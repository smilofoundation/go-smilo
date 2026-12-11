**TLDR:** go-ethereum 1.10.11, the thirtieth step, and a small one: 15 upstream commits, 24 files. A pending transaction is shown with the signer of the next block, a block imported while the snapshot is being generated is no longer called bad, `geth db get/put/delete` take string keys, `rlpdump -reverse` turns text into RLP. **Not taken:** the move of the reader methods of `BlockChain` into a new file (`#23735`: go-smilo's versions differ), and the `evm t9n` tool. No consensus rule changes, no database format change, no change of the config file, the commands or the flags (compared on both binaries).

## Behaviour which changes

- **A block imported while the snapshot is generating is not reported as BAD BLOCK** (`312e02bca`, `#23635`, `core/state/snapshot/generate.go`): after the generator was interrupted in the middle of an account's storage, its marker (account hash plus storage hash) could go backwards to the account hash, which upstream ties to a BAD BLOCK error of a block imported while the snapshot was generating (the cause of the error itself is upstream's account, not reproduced here). The generator keeps the longer marker now and logs `Snapshot generator went backwards` if it ever goes backwards. Upstream has no test and none was written here (the generator tests of the snapshot package pass); not reproduced.
- **Pending transactions in RPC output** (`433f0919c`, `#23765`): `newRPCPendingTransaction` takes the block number of the current header to choose the signer (it used block 0). **A private transaction keeps the Homestead signer** (go-smilo's rule from 1.10.10). New: `TestNewRPCPendingTransactionSender` (protected with and without a header, and private).
- **`geth db get`, `db put` and `db delete` take a key which is not hex** (`eaa24a8a1`, `#23744`): checked on both binaries on a `--dev` data directory: `db put hello 0x0102` and `db get hello` print `key 0x68656c6c6f: 0x0102` on this branch, and 1.10.10 refuses the key (`hex string without 0x prefix`). The value of `put` is still hex.
- **`rlpdump -reverse`** (`b8dc1e270`, `#23745`) converts the text form of a list (one element per line) into RLP: the example of the test (`[`, `""`, `[]`, `[ [] ]`, `5208`, `]`) gives `0xc780c0c1c0825208` on the built tool.
- Smaller: `cmd/puppeth` uses geth's prompt to read input (`#23718`), the description of `--gpo.maxprice` is right (`#23758`), a nilness check in the transaction fetcher is gone (`#23739`), typos, and tests which compared errors with `DeepEqual` (`#23624`).
- `geth version` shows `1.10.11.0` and `GETH Version: 1.10.11-stable`; `build/regression.mod` pins go-ethereum 1.10.11. The vendored go-ethereum is v1.10.11.

## Security

- No advisory is fixed by this release. Advisories with a later fix: CVE-2022-29177 (1.10.17), CVE-2023-40591 (1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- **`core: refactored blockchain.go`** (`c641cff51`, `#23735`): moves 366 lines of reader methods (`GetBlock`, `CurrentBlock`, `State`, `StateAt`, `Config` and so on) into a new `core/blockchain_reader.go`. It moves code and changes none, but go-smilo's versions of these methods differ (`State()` and `StateAt` return the public and the private state, `GasLimit` has go-smilo's rule, `Config` sits with the Autonity contract accessors, `GetAncestor` holds the chain lock), and the merge removed some of them in places which did not conflict: the file would not build. **`core/blockchain.go` stays as it was** (the whole upstream change in it is this move) and `blockchain_reader.go` is not added.
- **`evm t9n`** (`84d8eb2ca`, 256-bit field validations): go-smilo has no `evm t8n` tool.
- The `params` commits for the release cycle (the version is set by hand).

## Tests

- New: `internal/ethapi/rpctx_test.go` `TestNewRPCPendingTransactionSender`.
- Upstream's: `cmd/rlpdump/rlpdump_test.go` (the text to RLP cases) is in and passes; `rlp/raw_test.go` (vendored) and the websocket and p2p tests which no longer use `DeepEqual` on errors.

## Checked

- Vet of all packages: no compile error.
- The unit tests of all packages, the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of 1.10.10 and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and the three Docker spec packages (`functional`, `smilo/functional`, `tendermint/functional`): all exit 0.
- Binaries of 1.10.10 and of this branch: the commands (0 differences) and the 185 flags are the same, `geth db get/put` with a string key as above, `rlpdump -reverse` as above.
