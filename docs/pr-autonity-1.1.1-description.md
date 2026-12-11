# Update go-smilo to Autonity 1.1.1

**TLDR:** Autonity 1.1.1 (512 files, +125,000 and -65,000 lines of upstream's diff to 0.14.1) on go-smilo's go-ethereum 1.10.16 base. **A Tendermint header carries the epoch only at the end of an epoch (the committee changes there), the contracts have an omission accountability (a validator which does not take part in the consensus is penalised) and the nodes route the consensus messages through the clusters of the committee. It changes consensus rules, the header format, the receipts of the blocks, the genesis format and the contract state of Tendermint chains: an old network cannot be upgraded in place, old blocks do not replay and a network of old and new binaries cannot be run.** The other engines (Sport, SportDAO, Istanbul) keep their rules. To be tagged `v1.10.16.9`. Needs 0.14.1 (`v1.10.16.8`) merged first.

## Consensus and state transition changes (read first)

- **Epochs in the headers.** `Header.Committee` is gone. The header has an `Epoch` (committee, previous and next epoch block, omission delta, EIP-1559 parameters) only in the last block of an epoch; the committee of any height is read from the epoch headers (`EpochByHeight`). `types.Committee` is a struct now. The hash of a Tendermint header is Autonity's (checked with go-smilo's digest of Tendermint blocks put equal to Autonity's: every hash of Autonity's tests equals ours). The RPC and the JSON of a header have `epoch`, `activityProof`, `activityProofRound`.
- **Omission accountability.** The proposer puts an activity proof (an aggregate of the precommits of the block `delta` blocks before) in the header, the contract reads it (a precompile, `AbsenteesComputer`, and the EVM block context have the proof) and penalises the absentees. A proof which is not empty has to be valid, and it has to be empty in the first `delta` blocks of an epoch; a proposer which cannot make one leaves it empty.
- **The finalization of the contracts has a receipt now: the last receipt of every block of a Tendermint chain** (0.13.0 to 0.14.1 left it out, so the events of the finalization were in no log). It is in the receipt root.
- **Contracts.** Sources, bytecode and ABI of 1.1.1. The genesis deploys ten system contracts (Autonity, Accountability, Oracle, ACU, SupplyControl, Stabilization, UpgradeManager, InflationController, OmissionAccountability, Auctioneer). The two vesting contracts are gone (the Autonity contract has the schedules). The Go bindings are in the package `bindings`, generated with go-smilo's `abigen`.
- **Fees.** SmiloPay is unchanged ([Fees and SmiloPay](fees.md)) and London stays off: a Tendermint header decodes without a base fee. A successful report of a fault to the accountability contract (`handleMisbehaviour`, `handleAccusation`, `handleInnocenceProof`) is free like an oracle vote; the minimum gas price is the minimum base fee of the contracts config of the previous block.
- **Genesis.** New keys (`gasLimit`, `gasLimitBoundDivisor`, `baseFeeChangeDenominator`, `elasticityMultiplier`, `clusteringThreshold`, `withheldRewardsPool`, `withholdingThreshold`, `proposerRewardRate`, `oracleRewardRate`, `schedules`, `tokenMint`, `tokenBond`, `skipGenesisVerification`, the sections `omissionAccountability` and `asm.auctioneer`; a validator has `liquidStateContract` and `conversionRatio`, no `provableFaultCount`). A genesis of an earlier release stays valid: what it leaves out gets defaults, a look-back window of the omission accountability and a vote period of the oracle which fit a short epoch (an epoch of 30 blocks did not deploy with the defaults), and `tokenMint` and `tokenBond` are checked only when given. The symbols of the oracle are `*-USD` again.
- **Network.** The consensus messages are routed by the clusters of the committee (`consensus/tendermint/router`), the ACN dial history and the `DiscSyncFailed` suspension are Autonity's. **`--nogossip` has no effect** (upstream removed it): the flag and the key of the config files stay so that the files of 1.10.16.6 to .8 load, with a warning.
- **Chain data.** The headers and the contracts config of each block are stored (the epoch head marker, the config of the contracts by height); the verified state of a proposal is kept and not executed again when its block is committed.

## Found and fixed here, while porting

- Upstream's `Verify` of a BLS signature has a flag for the zero signature, and `common` has helpers go-smilo keeps in `cmn` (`NilValue`, `VoteCap`, ...): the replay maps them now (it did not know `common/fixsizecache`).
- Upstream's generated bindings build but do not unpack with go-smilo's `abi` (`cannot unmarshal *big.Int in to []interface {}`): regenerated with our `abigen`.
- `CallGetCommitteeEnodes` gave the second argument of `types.NewNodes` (the permissioning flag here) the ACN flag: the consensus network never found its peers.
- The EVM coinbase of the contracts' calls was recovered from the seal: zero while the proposer finalizes, the signer for the verifiers, so the state roots differed.
- A Tendermint header with the epoch refused by upstream's decoding without a base fee, the light chain reset itself at every start on chains without epochs, and the test server of the suspension had no clock: each found by the tests and fixed.

## Not taken, with the reason

- Bakerloo, Piccadilly and mainnet parameters and banners; `internal/monitor` (needs gopsutil v4, we vendor v2); upstream's rewrite of the miner (ours is agent based); the new `BLOCKHASH` through `GetHeaderByNumber` (the same result with instant finality); upstream's `accounts/abi`; Autonity's own contract tests (Truffle, Ape, `e2e_test`).
- New `UNLICENSED` Solidity files come with the contracts (`ScheduleController`, `DelegateCaller`, the interfaces of the schedule controller and of the upgrade manager, test contracts), as `UpgradeManager.sol` was.

## Verified

Local, on the final commit of the branch (`e602588ae`: the last commit changes documentation only):

- Unit tests of every package except `consensus/test`: 181 packages, 125 pass, 56 have no test files, none fail. Faulty validator tests (`-tags faulty`): pass.
- The 25 live Tendermint tests, one process each: 25 of 25 pass. They ran on the committed tree after a first full pass (25 of 25 too).
- `make test-e2e`: pass (`TestSportLottery`, `TestSportPresetNetworks`, `TestTendermintPrivateTransactions`).
- Docker specs (`make test-regression`, images built from this tree): 16 + 22 + 5 specs pass, 0 failed, 0 skipped. `go_smilo_regression` needs no branch for this release. The Tendermint nodes log "Failed to provide activity valid activity proof as proposer" 23 times in that run (the proposer had no precommits of the target height and left the proof empty, which upstream's code allows); I did not look into why these nodes lacked them.
- New tests of ours, each made to fail by breaking its change: the defaults and the checks of the protocol contracts config (`SetDefaults`, `PrepareProtocolContracts`), the look-back window and the oracle vote period of a short epoch, the free report of a fault to the accountability contract, the genesis check of the token allocation, and the plain-chain cases of the proposal cache.
- Hashes: the tests of the header hash of Autonity pass with go-smilo's digest of Tendermint blocks put equal to Autonity's, so the header of a Tendermint block hashes as upstream's.

Found by these runs and fixed here (see above): upstream's bindings fail at run time, the ACN flag misuse, the coinbase of the EVM, the light chain reset, short epochs against the new defaults, the missing clock of the test server.

Flakes, said plainly:

- `TestUpgradeMechanism` panicked once with a nil `transactor` in a first full live pass; it did not repeat in 5 reruns and passed in both full passes. I did not find the cause.
- `TestTendermintOneMalicious` failed once because the test engine reported a finalize error at shutdown as a test error; the engine logs it now (it was a teardown race of the test engine, not of the node).
- The first batch of light client tests hung 1500 seconds before the light chain fix; 15 plain and 12 loaded runs pass after it. That the reset was the cause is my reading, not proven.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`). Sources, bytecode and ABI are Autonity's files; the Go bindings were generated with go-smilo's own `abigen`.
- **No network of old and new binaries and no upgrade of a running chain.**
- The omission accountability ran in the live tests and in the unit tests of the precompile, not in a fault injection test of ours. In one live test a validator of a stake of 1 left the committee at the epoch end with the default inactivity threshold; I did not read its state to confirm it was the omission accountability.
