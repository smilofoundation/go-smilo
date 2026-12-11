# Update go-smilo to Autonity 0.12.0

**TLDR:** the system contracts and the fault detector of Autonity 0.12.0 (v0.10.1 to v0.12.0, 40 upstream commits), on go-smilo's go-ethereum 1.10.16 base. Tendermint chains now deploy six contracts at genesis (Autonity, Accountability, Oracle, and the ASM ones), a validator registers with a proof of its node key and its oracle key, the consensus message format changes, and a fault detector accuses, proves and slashes misbehaving validators. **It changes consensus rules, the consensus messages, the genesis format and the p2p protocol of Tendermint chains: an old network cannot be upgraded in place and a network of old and new binaries cannot be run.** To be tagged `v1.10.16.2`. Needs the branch of the same name in `go_smilo_regression` (merge it no later than this one).

## Consensus and state transition changes (read first)

- **Contracts.** Genesis deploys the Autonity contract of 0.12.0 and the Accountability, Oracle, ACU, SupplyControl and Stabilization contracts. Validators have an oracle address; accounts can mint and bond Newton at genesis (`newtonBalance`, `bonds`); the genesis has the sections `accountability`, `oracle` and `asm` (the first two take defaults when missing). Improved unbonding and slashing are in the contract. Blocks of 0.10.1 do not replay.
- **Registering a validator** takes the oracle address and a proof of the node key **and** the oracle key over the treasury (130 bytes). `geth genOwnershipProof --nodekey <file> --oraclekey <file> <treasury>` makes it and replaces `genEnodeProof`, whose proof the contract refuses.
- **Consensus messages.** The `message` package (it was `messageutils`) has new messages (signed, with a light proposal for proofs), and the engine keeps a store of them. Nodes of 0.10.1 and 0.12.0 do not understand each other.
- **p2p.** The `eth` protocol of Tendermint has a third message (0x13, the off chain accountability protocol): its length is 20 (it was 19). Every precompiled contract takes the block number (`Run(input, blockNumber)`).
- **Fault detector.** It reads the consensus messages, accuses, proves innocence and sends proofs of misbehaviour to the Accountability contract as transactions of the node key. Three precompiled contracts (addresses 252 to 254) verify the proofs: they exist on Tendermint chains only. A jailed validator's consensus messages are dropped by the engine.
- **A successful vote of a validator to the oracle contract is free:** what it paid for gas goes back to the sender, in coin and in SmiloPay, and the Autonity contract gets nothing from it. A failed vote, any other call and every contract creation pay as before. See `docs/fees.md`.
- **Rewards.** The contract pays a validator's own share to its treasury at once and the delegated part to its liquid contract. `finalize` reads the balance of the contract; the fee of a transaction goes to the contract in `TransitionDb`, as before.
- **London stays off.** Upstream turns it on by default for the genesis (`setDefaultHardforks`): not taken.
- **RPC.** `tendermint_getContractABI` returns the ABI as a JSON array (it was a string). The Autonity API of the node has the methods of the new contract.
- **Node.** `NewBlockChain` takes a creator of the contract backend and a logger (`nil` and `nil` where nothing reads the contract's events). The shared event mux and message store of the engine and the fault detector are made by `eth.New`.

## Found and fixed here, while porting

- **The precompiled contracts of the fault detector were written into the global sets while EVMs read them**: `TestTendermintStartStopFPlusOneNodes` crashed a node with `concurrent map read and map write`. They are registered for Tendermint chains only, under a lock (`vm.RegisterTendermintPrecompiles`); tests: the registry per chain, a run with `-race` while EVMs read it, the addresses absent from the global sets.
- **Upstream refunds the whole fee of a contract creation whose code starts with the selector of `vote`** (the recipient check is skipped when there is none): `TestOracleVoteIsFree` makes such a creation and fails on upstream's check.
- **The voters of the oracle contract had as many zero addresses as there are validators** (`make(..., len)` then `append`): `TestDefaultContractBindings` reads `getVoters` and fails on upstream's list.
- **The generated codec of a genesis account forgot `newtonBalance` and `bonds`**: a genesis file lost the stake of its accounts without an error. Fixed by hand (`TestGenesisAccountKeepsItsStake` fails without it).
- **Jailed validators.** A go-smilo block has no receipt for the finalization of the contracts, so the `SlashingEvent` of the accountability contract (emitted in `finalize`) is in no log, and the engine would have kept a validator jailed for good. The engine reads the release block from the contract at each head.

## Not taken, with the reason

- The instant metrics (`BufferedGauge` is a type of Autonity's `metrics` package; go-smilo takes `metrics` from go-ethereum), and the metrics of the miner built on them.
- The rename of the snap protocol (`06880410b`): nodes of an earlier go-smilo could not snap sync with it (it made the `eth` tests hang).
- The jail of p2p peers (`AddJail` has no caller upstream), the cherry-picks of go-ethereum 1.10.17 and later in `p2p/dnsdisc` and `p2p/enode` (they use generics and `go.mod` is `go 1.15`), `BenchmarkStateProcessor` (needs the state processor of go-ethereum 1.10.2x).
- `setDefaultHardforks`, Piccadilly and Bakerloo (Autonity's networks), README, logo, CI and build files.

## Verified

- Unit tests of every package (`go test` of all packages except `consensus/test`): pass. Faulty validator tests: pass.
- The 25 live Tendermint tests of `consensus/test`: pass in the six consensus groups of CI on the merged commit, and each of them passed locally on its own process before the last two fixes (`TestACGasFeesReachTheContract` counts what the contract redistributed now; `TestTendermintStartStopFPlusOneNodes` was the crash).
- `make test-e2e` (real geth and blackbox processes): pass. The three Docker spec packages (`make test-regression`): pass, locally and in CI.
- New tests: free oracle vote and the refunded creation, oracle voters, genesis stake codec, accountability genesis, precompiles by chain and under race, message 0x13, ownership proof (with Autonity's golden proof for its test keys), ABI JSON round trip, the contract deployed with all six contracts and an upgrade.

## Not verified, said plainly

- **The contract bytecode was not rebuilt from Solidity** (no `solc`, the download was denied). Sources, bytecode and ABI are Autonity's files. The Go bindings were generated with go-smilo's own `abigen`.
- **No live test makes a validator misbehave.** The rule engine and the proof verifiers are covered by upstream's unit tests (they pass); the contracts by the contract test. The byzantine live test of go-smilo (a proposer which changes the committee) produced no accountability event in 80 blocks, so it does not exercise the detector. A test with a validator which votes twice is still to write.
- Events which a contract emits while it finalizes a block (`Rewarded`, `NewEpoch`, `SlashingEvent`) are in no receipt, as in the earlier releases of go-smilo (Autonity stores a receipt for it).
- No network of old and new binaries, and no upgrade of a running chain (see the top).
- `docs/upgrade-gotchas.md` has a section for this port.
