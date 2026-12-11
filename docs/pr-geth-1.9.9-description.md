# Merge go-ethereum 1.9.9

**TLDR:** the second step of the sync. No consensus rule changes for go-smilo. To be tagged `v1.9.9.0`.

## Changes

- `PostChainEvents` is gone: block writing sends the chain events. We had done part of this already.
- Reorg log and side events are sent in order and before the insert returns, no longer from a goroutine, so while the chain lock is held. Subscribers are the miner and the log filters, neither takes that lock.
- A reorg no longer leaves the freezer's reinit broken (upstream's fix of its own 1.9.8 fix).
- `--override.muirglacier` overrides the fork block.
- The chain config prints the Muir Glacier block.

## Already here

- The Muir Glacier difficulty delay (EIP-2384) and its fork field.
- The fix for `abi` packing overwriting a `*big.Int`.

## Left out

- The refactor of the remote ethash sealer: our sealer is the older design of our miner.
- `les`: our light client is an older generation.

## Tests

- The end to end test chose ports which the system could hand to an outgoing connection before `geth` bound them. One run failed that way. It takes ports below that range now.
- Unit tests ran with the vector submodule checked out, plus end to end and byzantine tests.

## Security

- No go-ethereum advisory is fixed as early as 1.9.9.
