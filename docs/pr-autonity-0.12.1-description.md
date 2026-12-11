# Update go-smilo to Autonity 0.12.1

**TLDR:** the fixes of the contracts of Autonity 0.12.1 (v0.12.0 to v0.12.1, 22 upstream commits, most of them contract, documentation or test code). The unbonding of a validator's own stake and of a delegator is fixed, the symbols of the oracle are written `NTN-USD`, and the contract has a new field per validator. **The contracts change (bytecode, ABI, the struct of a validator and the accountability config): a chain of 0.12.0 cannot be upgraded in place.** To be tagged `v1.10.16.3`.

## Consensus and state transition changes

- **The contracts are the ones of 0.12.1** (bytecode and ABI of `params/generated`; not rebuilt with solc, as before). Blocks of 0.12.0 do not replay.
- **Validator struct:** new field `selfUnbondingStakeLocked` after `selfUnbondingShares` (genesis key `selfUnbondingStakeLocked`, zero by default).
- **Accountability config:** `latestAccountabilityEventsRange` is gone from the genesis and the contract. New default (`DefaultAccountabilityConfig`: window 100, slashing 10% and 20%, jail of 48 epochs) when the genesis has no `accountability` section.
- **Oracle:** the symbols are `AUD-USD`, `CAD-USD`, `EUR-USD`, `GBP-USD`, `JPY-USD`, `SEK-USD`, `ATN-USD`, `NTN-USD` (the ACU contract's too). The supply control contract starts with 2^256-1.
- **Unbonding:** a validator unbonding its own stake gets the Newton back and its self bonded stake goes down (`TestSelfUnbondingGivesTheStakeBack` fails on the contract of 0.12.0, where the self bonded stake stayed 100 after 40 were unbonded). Genesis bonding minor fix. `VerifySeal` of the Tendermint backend is removed, as upstream did (nothing called it but its own test, and it is not in go-smilo's engine interface); its test goes with it.

## Not taken

- Documentation, README, CI, the Python dependencies of the Docker tests, the testnet chain ids (`Set default parameters for testnets`: Autonity's networks), `gengen` (go-smilo has no such tool) and the dev mode fix (go-smilo has no Autonity dev mode).

## Verified

- Unit tests of every package: pass (one flake of `TestEthClient/TxInBlockInterrupted` in the full run, 6 of 6 passes alone).
- Live tests: the contract ones and the happy case locally, all 25 in the CI groups.
- Docker spec packages: in CI (the regression repository needs no change for this release).
- Not verified: the bytecode (no `solc`), no mixed network, no upgrade of a running chain.
