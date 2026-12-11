**TLDR:** go-ethereum 1.9.11 (#103) brought a console which crashes on a mistyped command, and send loops which can block. This takes go-ethereum's later fixes, adds two of our own, and is what `v1.9.11.0` should be tagged on.

## The console and its new JavaScript engine

On `master` today:

- `personal.unlockAccount()`, `personal.unlockAccount(null)`, `personal.sign()` and `admin.sleep()` **end the process**. With `geth console` that is the node.
- `personal.sign` with correct arguments fails with `invalid address`.
- `admin.sleepBlocks(0, 1)` is refused.
- `personal.newAccount(undefined)` creates an account whose password is the word `undefined`.

The console of `v1.9.10.0` had none of this.

- From go-ethereum: bd60295de, 3666da8a4, 5f6f5e345, ff23e265c and 32341f88e.
- Ours: a `null` still crashed `personal.sign` after these, and does in go-ethereum 1.10.16. All type checks now go through one function which takes `null` and `undefined`.
- Ours: `personal.newAccount` takes a string only, as before 1.9.11.

## Sending to peers

- 1.9.11 queues transactions for a goroutine which ends when a send fails, and queueing then blocks the caller until the peer is gone. The peer is now removed at once (93142e50c).
- No announcer goroutine for peers below `eth/65` (34ed2d834).

## Tests added

- Mistyped commands are answered; `personal.sign` and `admin.sleepBlocks` work.
- A peer which can't be written to is removed. Fails without the fix for transactions, announcements and blocks.

## How it was missed

- The test of #103 loaded every console extension and called none.
- Only the next release was read for fixes. The runbook now says to read the later history of what a release rewrites.
