# Merge go-ethereum 1.9.10

**TLDR:** the third step of the sync. No consensus rule changes. To be tagged `v1.9.10.0`.

## Changes

- A block and its receipts, difficulty and preimages are written in one batch. We had most of this; the extra difficulty write before it is gone. The difficulty stays cached, which that write also did: without it the start-stop tests crashed on a stopped node, caught by CI.
- Pending logs travel on a feed from the miner to the filters, no longer on the event bus. Our miner is older, so it was changed by hand, with a test.
- A full transaction pool drops transactions by 32 KB slots. Whether it is full still goes by their number, so its memory is not bounded by slots. The size limit of one transaction stays the chain's own (`custom_transaction_size_limit`), not go-ethereum's 64 KB.
- A propagated block whose uncles or transactions don't match its header is dropped.
- `ethapi` encodes uncle headers and pending blocks correctly.
- `p2p` waits for its listeners on shutdown and keeps its loop running if discovery hangs.
- `cmd/evm` can benchmark, and the console's `admin.exportChain` passes a block range (the RPC took one already).

## Already here

- Upstream's fix for decoding indexed integers and fixed bytes of events: our topic parsing is newer and does both.

## Left out

- The Route53 deployer of `devp2p`: it needs the AWS SDK.
- Upstream's fuzzers.
- `les`: our light client is an older generation. Only its API gained the pending logs method.

## Security

- No go-ethereum advisory is fixed as early as 1.9.10.
