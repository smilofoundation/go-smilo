# Update go-smilo to Autonity 0.12.2

**TLDR:** nothing of the node changes. Autonity 0.12.2 (v0.12.1 to v0.12.2, one commit, "Update Piccadilly and Bakerloo testnet config") changes the genesis allocations and the supply control settings of Autonity's own two testnets, and go-smilo has neither network. This pull request moves the version numbers so that the tag `v1.10.16.4` says which Autonity release the code has caught up with. `geth version` shows `1.10.16.4` and `Autonity Version: 0.12.2`.

## Checked

- The whole upstream diff of the release: `cmd/utils/flags.go` (imports), `core/genesis.go` and `params/config.go` (the two testnets), `params/version.go`. Nothing is read by a go-smilo network.
- Not taken: all of it, except the version.
- No consensus rule, state transition, genesis format, protocol or RPC changes. Tests: those of CI.
