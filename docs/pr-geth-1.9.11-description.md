**TLDR:** go-ethereum 1.9.11, the fourth step of the sync. It adds `eth/65` and rewrites the peer dialer. It also fixes two bugs of `--permissioned` which are older than this pull request. No consensus rule changes.

## Two older bugs, fixed

- **`--permissioned` admitted the wrong nodes.** A node listed in `permissioned-nodes.json` was refused, and admitted only if it was also in `disallowed-nodes.json`. A commit to fix lint (31dac741, 2020) turned Quorum's check around.
- **A permissioned node panicked when it stopped.**
- Both are in the code of every release from `v1.9.7.0` to `v1.9.10.0`. Reproduced on `v1.9.7.0`, `v1.9.7.4` and `v1.9.10.0`, and with the real `v1.9.10.0` binary: no peers, exit status 2.
- The fix of the first is its own commit.

## From go-ethereum

- `eth/65`: a node announces transactions by hash, and its peer fetches those it lacks. Every engine's message table has the new version.
- A new dial scheduler.
- The JavaScript engine of `geth console`, `geth attach` and `clef` rules is `goja` instead of `otto`. Scripts may behave differently, dates print differently.
- A block is sent whole to the square root of the peers, no longer to four at least. The others get its hash and fetch it.
- DNS node discovery (`--discovery.dns`), `geth dumpgenesis`, a parallel trie hasher, `abidump`.
- From 1.9.12: a goroutine leak of the new transaction announcer, and randomness in the new fetcher's test data.

## Where go-smilo differs from go-ethereum

- **Static nodes are dialed and kept however many peers there are,** as before. go-ethereum now counts them against the limit. On a permissioned node, which has no dynamic slots, nothing would have been dialed.
- `DialHistoryExpiration` still applies.
- **No default DNS discovery list.** go-ethereum's lists Ethereum's nodes.
- New accounts get the root of an empty trie. This needed `emptyRoot` of `core/state` to be that root: it was the hash of empty bytes.

## Compatibility

- Checked in a mixed network of this code and `v1.9.10.0`, two nodes each, under Tendermint (with private transactions) and Sport: new nodes speak `eth/65` to each other and `eth/64` to old ones.
- State roots are as before: a test holds three computed with `v1.9.10.0`.
- A config file written by `dumpconfig` of `v1.9.10.0` loads.

## Left out

- Upstream's fuzzers.

## Tests added

- Permission lists, a permissioned node dialing its whitelist, static peers above the limit.
- Dial scheduler: static nodes without dynamic slots. Three upstream tests are adapted to this.
- Every engine has every protocol version; every console extension loads.
- State roots; a dumped genesis keeps its hash.

## Known, not fixed here

- `geth --sport` does not start: `unsupported fork ordering`. It is the same with `v1.9.7.4` and `v1.9.10.0`. Fixing it means choosing the fork blocks of that preset.
