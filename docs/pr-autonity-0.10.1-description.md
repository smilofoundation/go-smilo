# Update go-smilo to Autonity 0.10.1

**TLDR:** the delegated proof of stake contract and the consensus engine of Autonity 0.10.1, on go-smilo's go-ethereum 1.10.16 base. It changes consensus rules, the header encoding and the genesis format of Tendermint chains: **an old Tendermint network cannot be upgraded in place, and old Tendermint blocks do not replay.** To be tagged `v1.10.16.1`. Needs the branch of the same name in `go_smilo_regression` (merge it no later than this one).

## Consensus and state transition changes (read first)

- **The contract is replaced.** Tendermint chains run the Autonity 0.10.1 contract: validators with bonded stake (NTN, `bond` takes no value), liquid stake contracts, epochs, a committee computed from the stake. Fees go to the contract and are shared at the end of an epoch. An in-place upgrade from the 0.7.1 contract is not supported and not tested.
- **`PastCommittedSeals` is removed from the header.** The header encoding and the eth RPC change, so old Tendermint blocks do not replay.
- **Tendermint genesis needs `validators`** (enode, treasury, bondedStake) and the settings `minBaseFee`, `blockPeriod`, `epochPeriod`, `unbondingPeriod`, `maxCommitteeSize`. `users` and `minGasPrice` are not accepted for Tendermint any more. Sport, SportDAO and Istanbul keep the old fields.
- **A validator registers with a proof of its enode** (`registerValidator(enode, proof)`). New commands: `geth genEnodeProof` and `geth genNodeKey`.
- **The whitelist is the enodes of all validators** of the contract after block 1 (the genesis list for block 1), not only the committee. Without it peers outside the committee were dropped.
- **The enode check precompile** returns (address, error flag); its gas is 5000.
- **Contract upgrade** goes through `EVM.Replace`, keeping the storage.
- **Block gas given to `finalize`** is gas price times gas used where the chain has no base fee.
- **London stays off.** The minimum base fee replaces the minimum gas price; SmiloPay still pays gas. The EIP-1559 header check runs only where the fork is on.
- **Header JSON (and RPC) of a Tendermint header** has flat fields: `committee` (`address`, `votingPower` as a hex quantity), `proposerSeal`, `round` (hex quantity), `committedSeals`. Other engines have none of them. A header of an earlier release (round as a number, fields on every header) is still read.
- **Receipts of a Tendermint block** have one more than the transactions (the `finalize` receipt): `ReadLogs` gives its logs the hash of the contract transaction.
- **`defaultMinSyncPeers` is 1** (it was 5): a chain with one validator syncs. The snap sync test sets 2.
- **Sport, SportDAO and Istanbul** got the new `HandleMsg(addr, msg, errCh)` signature. Without it the node's type assertion on `consensus.Handler` silently failed and **a Sport network produced no block** (found by the Docker specs, fixed here). Each engine now asserts `consensus.Handler` and `consensus.BFT` at compile time.
- **Removed:** `consensus/test_legacy` (its genesis was built from users), the economic metrics of the old contract.

## Consensus engine

- `consensus/tendermint/core` is split into packages (committee, constants, helpers, interfaces, messageutils, types). Voting power is a big integer; the committee is weighted random sampling from the contract state.
- The proposer waits for a candidate block (`NewCandidateBlockEvent`); the core stops with two loops.
- `node.CustomHandler` replaces behaviours of the core for the byzantine tests.
- p2p: the static dial pool and dial task are guarded against races, trusted nodes pass netrestrict, consensus enodes stay connected. The peer address is computed once.
- A freezer lookup finds BFT headers; the freezer header range limit allows a committee.
- The gas price oracle goroutine ends when its subscription ends (it leaked).
- `CopyHeader` copies field by field: it no longer reads the committee lookup of the original, which was a data race (test fails with `-race` on the old code).

## Tests

- 25 live Tendermint tests of Autonity's new harness (`consensus/test`), each run on its own through the CI script.
- New tests of ours, each checked to fail without its fix: header JSON round trip and an earlier release's header, `CopyHeader` keeps every field, `CopyHeader` while members are looked up (race), `ReadLogs` of a Tendermint block, sync with one peer, peer address, oracle goroutine end, enode proof (with Autonity's golden proof), the compile-time engine assertions.
- `hookStopNodeForever`: nodes stopped by `TestTendermintStopUpToFNodes` are counted as stopped. Before, the test hung 40 minutes.
- `make test-e2e` (real geth and blackbox processes): all three pass. The Tendermint e2e genesis is built with validators.

## What was not taken, and why

- The data race on `conn.flags`: go-smilo's flags are changed before the peer starts (`go test -race ./p2p` is clean).
- The static dial throttle: `startDial` already keeps the node in the dial history for 35 seconds.
- `FindPeers` without the lock: `allPeers` takes it.
- The empty block before the first transactions: go-smilo's miner has no such step.
- Autonity's `--dev` (a one validator Tendermint chain): it would replace the meaning of go-smilo's `--dev`.
- Setting the etherbase of a BFT chain: go-smilo refuses it already and uses the node key.
- "Remove permissioning", light client removal, `cmd/devp2p` removal, the import path rename, CI, Docker, README and version bumps: go-smilo keeps what it has.
- London and the base fee rules: decided separately, see `docs/fees.md`.

## Caveats

- **The contract bytecode was not rebuilt from Solidity.** There is no `solc` here and the download was denied. The sources, bytecode and ABI are Autonity 0.10.1's files, compared byte for byte. The Go binding in `consensus/test` was generated with go-smilo's `abigen`.
- **No mixed network** of old and new binaries: the header and the contract differ, so it is not a test. A network has to start again from a new genesis.
- **Two flakes under the load of the full unit run, not caused here:** `whisperv6` `TestSimulation` failed once (passed twice alone), and in the last full run `core` `TestTransactionIndices` failed once (`Oldest indexded block mismatch, want 69, have 100`; it waits a fixed 50 ms for the async indexer on an ethash chain, which this branch does not touch). It passed alone 3 of 3 and the whole `core` package 2 of 2. The other 111 packages pass.
- `docs/fees.md` has a new section on staking with this contract; staked SmiloPay stays "decided, not built yet".

## Before the merge

- smilofoundation/go_smilo_regression, branch `feature/autonity-0.10.1`: the Tendermint specs write the genesis with validators. The three Docker spec packages pass on this branch.
