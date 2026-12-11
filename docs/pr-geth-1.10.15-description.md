**TLDR:** go-ethereum 1.10.15, the thirty-fourth step, a small one: 11 upstream commits, 9 files. It fixes **a hang of the freezer** (a reader of a block body which is not in the freezer took its read lock twice, so a writer waiting in between blocked everything: the new test hangs on the old code every time), **`ethclient.SyncProgress`** (it could not decode what a node answers to `eth_syncing`: hex numbers), **a crash of the light client server** after a `setHead` (ported by hand into `les/server.go`) and three GraphQL fixes. No consensus rule change, no database format change, no change of the config file, the commands or the flags (compared on both binaries).

## Behaviour which changes

- **Freezer hang** (`66a908c5e`, `#24189`): `rawdb.ReadCanonicalBodyRLP` read the canonical hash with `ReadCanonicalHash` inside `ReadAncients`, which takes the freezer's read lock again; with a writer waiting for the lock, the second read lock waits for the writer and the writer for the first: a hang. It reads the hash of the key-value store directly now. `TestReadCanonicalBodyRLPWhileTheFreezerIsWritten` (ours: four readers, a writer which appends 300 blocks) **hangs on the old code in 3 runs out of 3 and passes on the new**; `TestReadCanonicalBodyRLPFromKeyValueStore` (ours) checks the value.
- **`ethclient.SyncProgress`** (`0169d579d`, `#24199`): the client decodes the hex numbers of `eth_syncing` (`rpcProgress`); it failed with `cannot unmarshal string into Go struct field SyncProgress.CurrentBlock of type uint64` before (checked by running the new test, ours, against the old file). **`SyncProgress` has `PulledStates` and `KnownStates` again** (1.10.14 had dropped them from go-smilo's `interfaces.go`; upstream keeps them as unused fast sync fields, and the client fills them).
- **Light client server, crash after a `setHead`** (`335914a63`, `#24200`): `FindCommonAncestor` can return nil and the announcement loop used its block number. Upstream's file is `les/server_handler.go`, which go-smilo does not have: **ported by hand** into the same loop of `les/server.go`. No test of ours (the loop needs a light client server on a chain which is rewound); the `les` tests pass.
- **GraphQL** (`c20de3c4b` `#24188`, `c0d17bca5` `#24190`, `3ccd6b6db` `#24191`): `status` of a pre-Byzantium receipt (with a post state) is null, the `blocks` query stops at the first block which does not exist and the `parent` field resolves the header first. New cases in `TestGraphQLBlockSerialization` (ours): **`blocks(from:9,to:13)` fails on the old file (HTTP 400) and passes on the new**; the two `parent` cases (a block's parent, the parent of genesis) **also pass on the old file**, so they do not show the fix; the pre-Byzantium status has no test (our test chain has no such receipt).
- **Smaller**: `core/asm`'s token order, a comment of `accounts`, a spelling mistake in `trie`.
- `geth version` shows `1.10.15.0` and `GETH Version: 1.10.15-stable`; `build/regression.mod` pins go-ethereum 1.10.15. The vendored go-ethereum is v1.10.15.

## Security

- No advisory is fixed by this release (the advisory list of go-ethereum has none with 1.10.15 as the patched version; read on 2026-12-05). Advisories with a later fix: CVE-2022-29177 (1.10.17), CVE-2023-40591 (1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it.**
- The freezer hang above is a denial of service in principle (a reader and a writer waiting for each other); upstream did not publish an advisory for it.

## Not taken

- Nothing of the release, except that `les/server_handler.go` does not exist here (see above).

## Tests

- New, ours: `core/rawdb/canonical_body_test.go` (two tests), `ethclient/syncprogress_test.go` (`TestSyncProgressDecodesTheAnswerOfANode`, fails on the old file), three cases in `graphql/graphql_test.go`.
- Each of them was run against the old file: the hang test hangs, the sync progress test fails, the `blocks` case fails, the two `parent` cases do not.

## Checked

- Vet of all packages: no compile error (all of its output read, not only its `vet:` lines).
- Binaries of 1.10.14 and of this branch: the 194 flags and the commands are the same, the dumped config files are the same and load both ways, a `--dev` data directory old, new, old, new keeps its balance and block number and shows no upgrade line, `typeof shh` is `object`, `eth.syncing` is `false` on both.
- The chain: the unit tests of all packages, the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of 1.10.14 and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and the three Docker spec packages (`functional`, `smilo/functional`, `tendermint/functional`): all exit 0.
- Not run: the light client server after a `setHead`, the status of a pre-Byzantium receipt through GraphQL.
