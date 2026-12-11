# Merge go-ethereum 1.9.8

**TLDR:** the first step of the go-ethereum sync. Mostly upstream cleanups. To be tagged `v1.9.8.0`.

## Changes

- `trie` caches clean nodes with fastcache instead of bigcache.
- `rpc` and `p2p/simulations` use gorilla/websocket.
- The dashboard is gone, with its `--dashboard` flags.
- `abigen` can alias names.
- Headers read from the freezer are compared with the wanted hash (upstream's test came with it).
- With that check, a node with an empty key-value store could no longer rebuild its indexes from the freezer. Upstream fixed this in 1.9.9, taken here, with a test.

## Upgrading

- Remove `--dashboard` flags: `geth` refuses unknown flags.
- A `[Dashboard]` section in a config file is ignored with a warning. Upstream refuses it, which would stop every node started with a file from an earlier `dumpconfig`.

## Tests

- 1.9.8 switches on an Istanbul case of the transaction vectors. Ours have no Istanbul entries, so the case runs only for vectors which have one.
- Checked once against upstream's newer vectors, which all have one: `TestTransaction` passes.

## Left out

- `les`: our light client is an older generation, so upstream's priority API and its deadlock fix don't apply.
- The miner race fix: our miner has no start channel.
- `cmn` keeps its content. Upstream's changes to `common` are in the vendored package already.
- The DNS mocking of enode URL tests: we pass the resolver as a parameter.

## Security

- No go-ethereum advisory is fixed as early as 1.9.8.

## How it was merged

- `.github/scripts/replay-upstream.py` replays a range now, with a dry run.
- Runbook and gotchas updated with what this step taught.
