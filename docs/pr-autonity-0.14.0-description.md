# Update go-smilo to Autonity 0.14.0

**TLDR:** Autonity 0.14.0 (31 upstream commits, about 48,000 lines) on go-smilo's go-ethereum 1.10.16 base. **The consensus key is used now: validators sign proposals, votes and the blocks they commit with BLS, and a block header carries one aggregate signature (the quorum certificate) in place of the list of ECDSA committed seals.** The contract gets NTN inflation and two vesting contracts, and the network gets peer suspension and an option to turn the gossip off. **It changes consensus rules, the header format, the signed messages, the genesis format and the contract state of Tendermint chains: an old network cannot be upgraded in place, old blocks do not replay and a network of old and new binaries cannot be run.** The other engines (Sport, SportDAO, Istanbul) keep their rules. To be tagged `v1.10.16.7`.

## Consensus and state transition changes (read first)

- **BLS signatures replace ECDSA in the Tendermint engine.** A proposal, a prevote and a precommit are signed with the consensus key of the validator. The votes of a round are aggregated (`backend/aggregator.go`) and a block is committed with the aggregate of the precommits and the bitmap of who signed. Blocks and messages of 0.13.0 do not verify.
- **The header changes.** `QuorumCertificate` (aggregate BLS signature and signers) replaces `CommittedSeals` for Tendermint headers; the committee in a header has the consensus key and the index of each member. The RPC and the JSON of a header have `quorumCertificate`. The hash of a Tendermint header is still go-smilo's (it includes the committee and the proposer seal). Headers of the other engines are unchanged (`committedSeals` in `extraData`).
- **Contracts.** Sources, bytecode and ABI of 0.14.0 (`contracts/autonity_tendermint_0130`, the Go package keeps its name): inflation of NTN (`InflationController`), the stakable and non stakable vesting contracts, the round data of the oracle has a boolean `success` in place of a status code, a validator can update the IP and port of its enode (`updateEnode`), changes of the Liquid contract. The genesis deploys ten system contracts now (three new ones). `atnTotalRedistributed` replaces `totalRedistributed`. The oracle symbols are `ATN-USDC`, `NTN-USDC`.
- **Genesis.** `initialInflationReserve` (hex or decimal, zero when it is missing: a genesis of 0.13.0 stays valid). The bonds of the genesis accounts are given to the contract as a sorted list: a map would put the contract in another state on another node.
- **p2p.** A peer which sends an invalid message is suspended for a number of blocks and refused when it connects again: 60 blocks for a message the p2p layer can not decode, and for a protocol error of the consensus network (ACN); one epoch for a message of the consensus network with a bad signature. `--nogossip` stops a node from forwarding the consensus messages it receives (it is written to a config file only when it is set). The cache of the messages a peer is known to have is on the peer (`consensus.Peer.Cache`).
- **Fees.** SmiloPay is unchanged ([Fees and SmiloPay](fees.md)): the inflation pays Newton, not gas, and London stays off.

## Found and fixed here, while porting

- The replay deleted five live test files of ours (the tests Autonity moved into its own framework) and left upstream's fault detector module tests. Restored and removed.
- Upstream's core tests polled `Controller.Satisfied` (a newer gomock) and waited forever on a missing call: `waitForExpects` reports the missing call after 10 seconds now.
- A propose timer which `TestProposeTimeout` left running fired on a finished mock and panicked the package a few seconds later.
- `TestUnhandledMsgs` verifies 3,000 BLS signatures within 10 seconds and failed in a run of the whole module: 60 seconds now.

## Not taken, with the reason

- Piccadilly parameters, banners and genesis (`PiccadillyChainConfig`), `genesisCountdown` and `validatorController` of `eth/backend.go` (launch helpers), the changes of upstream's miner worker (ours is agent based), the instant metrics (`BufferedGauge`: no-ops), generics, `any`, `min`, `max`, `atomic.Bool`, `go.uber.org/mock` (go-smilo is at language level 1.15).
- Autonity's `e2e_test`, `docker_e2e_test`, Ape/truffle tooling and CI.

## Verified

Everything below ran on the code of this branch as of `335b2e40b` (the commits after it change documentation and formatting only: `gofmt` of two files).

- Unit tests of every package except `consensus/test`: 118 packages pass (115 in 0.13.0), no test skipped by this change. Faulty validator tests (`-tags faulty`): pass.
- The 25 live Tendermint tests of `consensus/test`, each in its own process: all 25 pass, now with BLS signatures and aggregation. (An earlier run of the same tests, before two fixes, had 24 pass and `TestTendermintOneMalicious` panic: see below.) `TestRewardDistribution` is skipped by the repository since before this change.
- `make test-e2e`: pass (Tendermint with private transactions through `--autonitykeys`, Sport networks).
- Docker specs (`make test-regression`, images built from this tree): 16 + 22 + 5 specs pass, 0 skipped. `go_smilo_regression` needs no change for this release (no branch of the same name).
- 7 test names of `master` are gone: `TestDecodeProof` and `TestVerifyProofSignatures` (`TestDecodeAndVerifyProofs` of upstream), `TestEthExecutionLayerGraph` (the topology takes no diameter now: `TestGraphDegree`, `TestGraphDiamter`, `TestEdgeDirection`), `TestHandleCheckedMessage` (the core does not verify messages any more, the aggregator and `PreValidate` do), `TestProcessMsg` and `TestRuleEngine` (renamed in upstream's fault detector tests), `TestResetPeerCache` (the code is gone). 47 names are new, among them upstream's tests of the BLS code, the messages, the signers, the topology and the engine.
- New tests of ours, each made to fail by breaking the change they hold: the aggregator (valid batch, invalid signature found and its sender told and ignored, known and ignored votes skipped, power kept, power contribution: five breaks), peer suspension in the server (two breaks), `--nogossip`, the sorted genesis bonds, the inflation reserve default, `CopyHeader` and `Committee.String` of members with no key, the signed convexity and the stored chain config read back, the RPC header with `quorumCertificate`, the engine `Close` and the accountability message, the stop of the core (ported, `TestStopLeavesNoTimeout`), and the deployment of the ten system contracts (a missing deployment fails it, by a revert of a later step).

Found by these runs and fixed here:

- `make test-e2e` failed (`TestTendermintPrivateTransactions`): the default inflation curve convexity is negative, go-ethereum's `HexOrDecimal256` writes `-0x1a5e27eef13e0000` and does not read it, so the stored chain config of every Tendermint chain did not parse and a node which started from a database made by `geth init` ran as another chain (its log says `Invalid chain config JSON`). The in-process live tests did not show it. `params.SignedHexOrDecimal256` is the type of that field; upstream changed `common/math` for this, which the replay skips.
- `TestTendermintOneMalicious` panicked: the test engine adds committee members with no decoded consensus key and `CopyHeader`, `Committee.String` and the comparison of the committee in `VerifyProposal` dereferenced it. The comparison is on the key bytes now (the key is made from them), and with the committee check of `VerifyProposal` turned off the test fails (checked).
- Two tests failed in one full unit run which shared the machine with my mutation runs (`core.TestTransactionIndices`, `whisperv6.TestMessageSeal`, code this change does not touch); 30 of 30 runs of each alone pass and the next clean full run had no failure. I did not find their cause.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`). Sources, bytecode and ABI are Autonity's files. The Go bindings were generated with go-smilo's own `abigen` (the recipe reproduced the 0.13.0 bindings byte for byte first).
- **No network of old and new binaries and no upgrade of a running chain.**
- The inflation and the vesting contracts are deployed at genesis and covered by Autonity's own contract tests where they were ported; no live test lets an epoch pass with an inflation reserve or a vesting schedule.
- The aggregation under real network conditions (a lossy network, a validator which signs wrongly in a live network) is covered by the unit tests of the aggregator and the live tests, not by a fault injection test of ours. Autonity's own `TestFindInvalid` and the other tests of the BLS code run here.
- `docs/upgrade-gotchas.md` has a section for this port.
