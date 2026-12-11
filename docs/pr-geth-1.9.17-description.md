**TLDR:** go-ethereum 1.9.17, the tenth step. The EVM's calls and the transaction pool allocate less, and the flag helpers move to `internal/flags`. The light client's pruning is not taken. No consensus rule changes.

## From go-ethereum

- CALL, CALLCODE, DELEGATECALL and STATICCALL no longer build a contract for a precompile or for an account without code. Same results, same gas.
- The transaction pool needs fewer allocations when it promotes transactions.
- `--dev` chains start with a block gas limit of 11.5 million and the BLAKE2b precompile funded, so their genesis hash is not the one of earlier releases. They are ephemeral.
- ethstats reconnects, and answers the pings of its server.
- discovery: v4 table nodes need an IP, v5 forgets the ping echo of a pong which timed out.
- Better log lines for freezer failures.
- `clef` takes `--http.port`. `--rpcport` still works.
- The flag helpers (`NewApp` and the help templates) are in `internal/flags`.
- `trie.Database.Commit` takes a callback.

## Kept as go-smilo has it

- Public or private state in all four calls and the transfer rules of Quorum around them, written again on the new structure of the call functions. Precompiles come from `evm.precompile`, which also holds the one of the Autonity contract (`checkEnode`, on Tendermint chains only).
- `params.GetImmutabilityThreshold()`, Quorum's limit for the fork ancestry, which the downloader sets at start.
- The snapshot account with SmiloPay.
- `accounts/abi`, `les` and `light`.

## Not taken

- Pruning of light chain data (`6eef141ae`) and `--light.nopruning`: there is no light client behind it. What the commit changes outside `les` is taken where something else needs it: the callback of `trie.Database.Commit` and the context of `GetTd`.
- The changes of `evm t8n`.
- `MakeChainDatabase` opens the light database without a freezer in go-ethereum now. Ours keeps the freezer.

## Fixes taken from 1.9.18

- None. `c37444740` and `5413df1df` (queued transaction eviction) mend an old fault and not code of 1.9.17.

## Security

- go-ethereum 1.9.17 is also affected by CVE-2020-26242 (`MULMOD` by zero, in `uint256` v1.1.0). We use v1.1.1 since 1.9.16: `go.mod` keeps it, and `core/vm/mulmod_test.go` guards it.
- Other advisories have 1.9.17 in their range, and are fixed in later go-ethereum releases: CVE-2020-26265 (consensus flaw) was taken earlier. CVE-2020-26240 (Ethash DAG generation), CVE-2020-26264 (LES server) and CVE-2020-28362 (Go's math/big) are not checked against our code in this step.

## Tests

- `core/vm/call_variants_test.go`: the four calls on code of the private state, a revert, an invalid opcode, a precompile and an empty account. It passes on the code of `v1.9.16.0` as well as on this branch, and fails when the gas of a revert or of a static call is wrong.
- Upstream's tests for the pool, tracer, `trie`, discovery and the flags.

## Checked

- Unit tests of all packages (93 packages), the byzantine validator tests, the end to end tests (Tendermint, Sport lottery, the network flags) and `TestTendermintStartStopFPlusTwoNodes`. All passed at the first run.
- The end to end networks again with the even validators on a binary of `v1.9.16.0` and the others on this branch: private and failing transactions included. With a binary path which doesn't exist the test fails, so the old binary did run.
- All 42 Docker specs.
- `call_variants_test.go` gives the same results on the code of `v1.9.16.0` and on this branch, and fails with a wrong gas result.
