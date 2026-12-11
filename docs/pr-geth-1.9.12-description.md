**TLDR:** go-ethereum 1.9.12, the fifth step of the sync. A small release: one change to how `eth_call` behaves, and a data race fix. No consensus rule changes.

## From go-ethereum

- **`eth_call` and `eth_estimateGas` without `from` run as the zero address.** They ran as the node's first account. A contract which checks its caller answers differently.
- A data race in the downloader is fixed.
- `mobile`: `CallOpts.SetFrom`.
- `retesteth` has longer HTTP timeouts.
- `core/vm` uses its own constant for the `SLOAD` gas of EIP-2200. The value is the same, 800.

## Left out

- Light client (`les`) changes: upstream splits its peers into client and server ones, ours is an older generation.
- go-ethereum's move of `golang.org/x/crypto`: our vendored one is newer already.

## Tests added

- `eth_call` without a sender runs as the zero address, on a node with an account, and a given sender is used.

## Seen once, not explained

- `TestCancel63Fast` of `eth/downloader` hung in one full unit run of this branch, in state sync.
- Not reproduced: 200 repeats of it, 15 runs of the package, and 1,600 repeats of the cancel tests under load. `master` did the same in the last two.
- The only change of this release in that package moves a lock, and no goroutine was waiting on one.
- The package does hang under load on `master`, in its throttling tests.
- go-ethereum 1.9.16 fixes a way for state sync to stall (967d8de77). It may be this one; I have not shown that.
