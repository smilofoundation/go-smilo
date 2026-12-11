# rpc: a call with a cancelled context must not reach the server

**TLDR:** `rpc.Client.send` chose at random between sending a request and returning the error of a context which was already done, so the server could run a call whose caller had been told it was cancelled, and the caller could even get a result back. Found as the flake `TestEthClient/TxInBlockInterrupted`, which failed in full unit runs and once on `master` CI. The check of the context now comes first. No consensus rule, state transition, genesis, protocol or RPC format changes.

## The bug

- `Client.send` does `select { case c.reqInit <- op: ...; case <-ctx.Done(): return ctx.Err() }`. With a context which is done and a dispatcher which is ready, Go picks a case at random: about half of the calls are sent.
- A sent call is run by the server in its own goroutine, whatever the caller was told. For a node this is a transaction sent, or a mining start, after its caller got `context canceled`.
- If the answer is back before the client waits for it, `op.wait` can return the result too: `TransactionInBlock` with a cancelled context returned a transaction, which is what failed in `TestEthClient/TxInBlockInterrupted` (1 failure in 400 runs of the test alone).
- go-ethereum 1.10.16 has the same code; go-smilo's `rpc` is its own copy, so the fix is made here.

## Fix and tests

- `send` returns `ctx.Err()` first, before anything is sent (it covers `CallContext`, `BatchCallContext`, subscriptions; HTTP clients already fail on a cancelled request context).
- `TestCallWithDoneContextSendsNothing`: 300 calls and 300 batch calls with a cancelled context all return `context.Canceled`, and the server ran none of them. **Without the fix it fails every time** (3 of 3: `CallContext` returned `nil`).
- `TestEthClient/TxInBlockInterrupted`: 1500 runs alone, 0 failures after the fix.
- Unit tests of `rpc`, `ethclient`, `node`, `p2p/simulations` and `cmd/geth`: pass (261 tests).

## Not verified

- `TestHTTPNodeRPC` of `p2p/simulations` failed once on the CI of the 0.12.3 pull request (`context deadline exceeded` after 10 s) and passed on the rerun and 15 of 15 locally. I do not know that it has the same cause: a timeout is not a cancelled context. It is still open.
