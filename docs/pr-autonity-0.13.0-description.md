# Update go-smilo to Autonity 0.13.0

**TLDR:** Autonity 0.13.0 (42 upstream commits, about 48,000 lines) on go-smilo's go-ethereum 1.10.16 base. Validators get a BLS consensus key, Tendermint chains get their own consensus network (ACN) between the committee members, the committee is chosen by a precompiled contract, and the hashes which Tendermint signs change from Keccak to blake2b. **It changes consensus rules, the signed hashes, the consensus messages, the genesis format and the p2p protocol of Tendermint chains: an old network cannot be upgraded in place and a network of old and new binaries cannot be run.** The other engines (Sport, SportDAO, Istanbul) keep their rules. To be tagged `v1.10.16.6`. Needs the branch of the same name in `go_smilo_regression` (merge it no later than this one).

## Consensus and state transition changes (read first)

- **Hashes of Tendermint chains are blake2b, not Keccak.** The signature hash of a header (`SigHash`), the hash of consensus messages and the hash of committed seals changed (`autcrypto.Hash`). Blocks of 0.12.3 do not verify and do not replay. Sport, SportDAO and Istanbul keep Keccak (`SigHash` looks at the mix digest).
- **Validators have a consensus key (BLS, 48 bytes).** Genesis validators need `consensusKey` and an oracle address (a genesis without them is refused); `registerValidator` takes a proof of possession of the key, checked by a precompile (address 251). The proof of ownership printed by `geth genOwnershipProof` is 226 bytes now: the two ECDSA signatures (node key, oracle key) and the BLS proof. The committee in a block header carries the key of each member; it is not part of the header hash.
- **The engine does not sign with the consensus key.** As in Autonity 0.13.0, the key is onboarded and stored, nothing uses it yet.
- **Contracts.** Sources, bytecode and ABI of the Autonity, Accountability, Oracle, ASM contracts and the new upgrade manager are Autonity's 0.13.0 files (`contracts/autonity_tendermint_0130`, renamed from `0120`). New precompiles on Tendermint chains: upgrade of a contract (249), committee selection (250), proof of possession (251); the fault detector's ones stay at 252 to 254. The contract's jailbound status, the refusal to bond to a jailed validator and the other contract fixes come with the contract. The contract is larger than the limit of EIP-170 and may be, as before, only when the protocol deploys it.
- **The committee is selected by the precompile.** `TestComputeCommittee` runs the contract's own checks of the committee (sorted by stake, sizes, stakes, oracle addresses, enodes, consensus keys) on what the precompile returns; it fails when the precompile's committee size is wrong.
- **p2p.** Tendermint chains have a second p2p network, the consensus network (ACN, protocol `acn`, 22 message codes, default port 20203), between the members of the committee. The consensus, sync and accountability messages go over it, so the `tendermint` capability of the execution network has only the 17 codes of eth (it had 20). An enode in a genesis can carry the endpoint (`?acn=host:port`). A node of the committee connects on the execution network to a subset of the committee (a graph topology of diameter 2) and keeps the committee peers whatever `MaxPeers` says; static and trusted peers are kept too.
- **Miner.** On a Tendermint chain the miner starts the engine once the node is in sync with its peers (`SyncedEvent`); `--mine` and a node which `StartMining` is called on start at once (`ForceStart`), as in Autonity.
- **Node keys.** `--autonitykeys <file>` and `--autonitykeyshex` give the node key and the consensus key. `--nodekey`, `--nodekeyhex` and `geth genNodeKey` of the earlier releases stay for the other engines: a node key alone gets the consensus key saved with it in the data directory, or a new one. A data directory with only `geth/nodekey` keeps its identity and gets `geth/autonitykeys`. `geth genAutonityKeys <file>` makes the new file.
- **Config file.** `[Node.ConsensusP2P]` (8 keys) is new in `geth dumpconfig`: the release before refuses a config file written by this one. The consensus key is never written.
- **RPC.** The committee in a header has a `consensusKey` (hex) for each member; headers of earlier releases decode without it.
- **London stays off.** SmiloPay is unchanged ([Fees and SmiloPay](fees.md)).

## Found and fixed here, while porting

- `makeFullNode` called `RegisterEthService` twice (a hunk which merged without a conflict): every `geth` start failed with `resource temporarily unavailable`. Found by the tests of `cmd/geth`.
- `VerifyProposal` lost upstream's `ErrAlreadyHaveBlock` for a block the chain has already; with a quorum of precommits the core then panics ("Fatal Safety Error"). Restored, also for a block which enters the chain between two checks (`TestProposalOfABlockOfTheChainIsAnAlreadyKnownBlock`).
- The consensus network was started for every chain: `geth` of a Sport or developer chain opened a second listener and waited about two seconds for a NAT discovery (`TestConsensusServerStartsOnlyWithProtocols`).
- Upstream's peer limit dropped static peers over `MaxPeers` (`TestServerDialsEveryStaticPeer`).
- `CopyHeader` dropped the consensus key of the committee members (also in upstream).
- `dumpconfig` failed on the nil consensus key (`toml:"-"` now).
- Upstream's replayed tests had two live tests skipped (`TestAutoMiningForNonCommitteeValidator`, `TestAutoMiningForNewSelectedValidator`): they run here, 10 of 10 for the second one alone. Three tests of the blst package which upstream skips run here, the one of a minute only without `-short`.

## Not taken, with the reason

- Discovery magic header and the protocol id of discovery v5 (`315082b01`, `e013bfad0`), snappy for the messages (`4504e8acc`): Sport, SportDAO and Istanbul share both.
- The instant metrics (`BufferedGauge`) again, the testnet configs, README, CI, Ape and truffle tooling, `go 1.21` (generics, `any`, `min`, `slices`, `go.uber.org/mock` are taken out).
- Tests of code which does not exist any more: the old message set and `AcceptVote`, `VerifyCommittedSeal` of the precommit handler, the `crypto` package of the engine. What they covered is in the tests of the new message package, `verifyCommittedSeals` (`engine_test.go`) and `TestAutonityPOPProof`.

## Verified

Everything below ran on the tip of this branch (`20d3a8172`) unless it says otherwise.

- Unit tests of every package except `consensus/test`: 115 packages pass. Faulty validator tests (`-tags faulty`): pass.
- `make test-e2e`: pass (Tendermint network with private transactions through `--autonitykeys` and ACN; Sport networks through `--nodekey`).
- Docker specs, the three packages of `make test-regression` run one by one: pass (8 + 1 + 1 tests, none skipped), with the images built from this tree (blst compiles on Alpine/musl) and the branch of the same name of the regression repository.
- The 25 live Tendermint tests of `consensus/test`, each in its own process: all 25 pass on the tip, locally, and in the six consensus groups of `ci`. The two auto mining tests which upstream skips are restored and run (17 s and 27 s; `TestAutoMiningForNewSelectedValidator` 10 of 10 alone). `TestRewardDistribution` is skipped by the repository since before this change ("to be done in epoch approach").
- New tests, each made to fail by removing the change where a Go change can: ACN server start condition; key resolution of a lone node key and of an earlier data directory; the `--nodekey` flags and their exclusion with the keys file; the golden proofs of Autonity's own command (226 bytes, BLS part too), `genNodeKey`, `genAutonityKeys`, a proof without the oracle key; `ErrAlreadyHaveBlock`; `CopyHeader` and the JSON of the committee keys; the config keys; the miner waiting for the sync, not starting after a failed sync, `ForceStart`, and other chains not waiting; the ACN handshake (network, genesis, version) and peer set; a bonding to a validator which is not active when the epoch ends is refused (it is the contract's behaviour: no Go change makes it fail, removing the pause does); the contract tests of Autonity 0.13.0 (committee computation, proposer election) and the precompiles.
- 21 test names of `master` are gone: they tested code which does not exist any more (the old message set, `AcceptVote`, `VerifyCommittedSeal` of the precommit handler, the `crypto` package of the engine, `genOwnershipProof` of 0.12), or were renamed (`TestNodeKeyPersistency` is `TestAutonityKeysPersistency`, `TestBackendHeadBlock` is `TestBackendLastCommittedProposal`). `TestCoreStateWhenStopped` and `TestGenOwnershipProofNeedsTheOracleKey` were restored.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`). Sources, bytecode and ABI are Autonity's files. The Go bindings were generated with go-smilo's own `abigen`.
- **No network of old and new binaries and no upgrade of a running chain.**
- Behaviour which only the contract has (jailbound validators, bonding to a jailed validator) is covered by Autonity's own contract tests where they were ported, not by a live test with a validator which misbehaves.
- A node which starts with `--mine` skips the wait for sync (as in Autonity), so the wait is only exercised by nodes which start mining by themselves in the committee.
- Events a contract emits while it finalizes a block are in no receipt, as before.
- `docs/upgrade-gotchas.md` has a section for this port.
