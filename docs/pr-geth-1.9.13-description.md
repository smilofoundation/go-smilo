**TLDR:** go-ethereum 1.9.13, the sixth step. State snapshots (experimental, only with `--snapshot`), a new way of syncing and shutting down, and `eth_call` no longer gives the caller money. No consensus rule changes.

## Snapshots carry SmiloPay

- go-ethereum's snapshot of an account holds nonce, balance, storage root and code hash. go-smilo's accounts also hold SmiloPay and the block it was last updated at.
- Taken as it is, a node with `--snapshot` would have handed out accounts without them, and disagreed with the others.
- Both are added to the snapshot's account: writing it, reading it, building it from the trie and back.
- The private state has no snapshot.

## Behaviour which changes

- **`eth_call` and `eth_estimateGas`:** the default gas price is zero, and the caller is no longer given balance or SmiloPay. A call with a gas price needs both, as a transaction would.
- `debug_accountRange` takes a block number or hash and returns a dump.
- HTTP and websocket can share a port.
- Syncing is started by one loop, on peer events. It still syncs only when a peer is ahead.

## Kept as go-smilo has it

- `--testnet` is Smilo's test network. go-ethereum's rename to `--ropsten` is left out.
- The node stops in our order: block insertion, peers, miner, engine, then the chain.
- Permissions are told the node is in sync, and fast sync is turned back on for a node rewound below it.
- `accounts/abi` is ahead of 1.9.13 and keeps its code. The fix of negative integers in log filters is there already.
- The transaction size limit stays the chain's own. go-ethereum's 128 KB does not apply.
- The light client (`les`).

## Fixes taken from 1.9.14

- Archive mode no longer turns snapshots on by itself.
- Shutting down aborts a running download.
- Snapshot iterators and journal: c036fe35a, 8a2e8faad, 7599999dc, 4b6f6ffe2.

## Tests added

- Snapshot: SmiloPay is read through it, changes give the same state root with and without it, and the state rebuilt from it matches. Fails if SmiloPay is left out of writing or reading.
- `eth_call`: the caller's balance is seen as it is, and a gas price needs funds.
