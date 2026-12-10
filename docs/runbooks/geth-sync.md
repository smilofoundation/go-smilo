# Sync with go-ethereum

**TLDR:** go-smilo's node code is based on go-ethereum 1.17.11 (the latest release, 2026-12-10), taken one release at a time: tags `v1.10.17.0` to `v1.10.26.0` (1.10 line, Merge parts left out), then `v1.11.0.0` to `v1.17.11.0` (the node itself, one commit and one tag per release). The Autonity releases up to 1.1.2 are ported. The sections below the status are the history of the plan: they say 1.10.18 or 1.10.26 where the sync stood when they were written. For how a release is ported now, see [Port go-ethereum to the node](geth-node-port.md); the list of tags is [Releases and tags](../releases.md).

Go-ethereum's `go` directive moves with its releases (1.16 at 1.10.18, 1.17 at 1.10.19, 1.18 at 1.11.0, 1.19 at 1.12.0, 1.20 at 1.13.0, 1.21 at 1.14.0, 1.22 at 1.15.0, 1.23 at 1.16.0, 1.24 at 1.17.0): so does go-smilo's `go.mod`, one step at a time. Release 1.10.20 moves the command line of go-ethereum to `urfave/cli` v2, which touches every flag and command of `cmd/`.

Read the [upgrade gotchas](../upgrade-gotchas.md) first.

## Where things stand (2026-12-10)

- The node code is on go-ethereum 1.17.11 (`params/version.go`: `SmiloVersion` 1.17.11). Vendored go-ethereum packages are 1.17.11 (`vendor/modules.txt`), except a few older hand-maintained copies (`crypto/secp256k1`, with the coordinate checks of 1.16.9 and 1.17.0 added by hand).
- Taken: Shanghai, Cancun and Prague, each gated by its fork time (`shanghaiTime`, `cancunTime`, `pragueTime`): a chain without the time behaves as before. Not taken: Osaka and Amsterdam, eth/69 and later (the node speaks eth/68 and snap/1), history modes, the new log index, verkle, pathdb for the node (it exists and is refused), abigen v2.
- Open: the precompile result cache and the PGO interpreter dispatch (issue 184 is in the same area), the second state format (issue 182). The full list is at the end of [Port go-ethereum to the node](geth-node-port.md).
- A new go-ethereum release: replay it as in that runbook, one commit, add its line to the release list, add to the [upgrade gotchas](../upgrade-gotchas.md).

## Where things stood (checked 2026-12-04, history)

- go-smilo node code: geth 1.10.18, Quorum 2.6.0 (`params/version.go`). Steps 1.9.8 to 1.10.18 are done.
- Vendored go-ethereum packages (`common`, `crypto`, `rlp` and so on): 1.10.18 (`vendor/modules.txt`).
- Autonity releases, by the newest geth release in their history:
  - 0.6.0: 1.9.15
  - 0.7.0 and 0.7.1: 1.9.23
  - 0.10.1 to 1.1.2: 1.10.16
- Quorum releases (`params/version.go` of each):
  - 2.6.0 to 21.1.0: 1.9.7
  - 21.4.0: 1.9.20
  - 21.10.0: 1.9.25
  - 22.4.0: 1.10.0
  - 22.7.0: 1.10.2
  - 23.4.0 and 24.4.0: 1.10.3
- The `Consensys/quorum` repository is archived: it will not move past 1.10.3.
- geth 1.9.23 to 1.10.16 changes 859 Go files, vendored and generated ones not counted.
- The ports of Autonity 0.7.0 and 0.7.1 left out the geth upgrade which 0.7.0 contains.

## The path

**TLDR:** one go-ethereum patch release per pull request and tag, 1.9.8 first. Quorum's merges are the reference for private state.

- Small steps can each be tested, merged and tagged `v<geth>.0`. A single jump can't be checked half way.
- Measured on 2026-11-30 by a trial three-way merge which writes nothing:
  - 1.9.7 to 1.9.8: conflicts in 46 files, 92 places.
  - Quorum 2.6.0 to 21.4.0 (geth 1.9.20) in one jump: 239 files, 863 places.
- Later patch steps can only be measured once the step before is merged.
- The cost: the same places may conflict in several steps, and we resolve private state ourselves.
- Where a conflict involves private state, look at how Quorum resolved it: 21.4.0 (geth 1.9.20), 21.10.0 (1.9.25), 22.4.0 (1.10.0), 23.4.0 (1.10.3).
- The vendored go-ethereum packages are the version of the last step, not of the next one: 1.9.16 needed the bump (`crypto.KeccakState`, `uint256`). Check `vendor/modules.txt`, and see below for how to change it.

## Where the sync stood, and what 1.11.0 needed (2026-12-07, history)

**TLDR:** go-smilo is synced with every go-ethereum release up to 1.10.26 (`v1.10.17.0` to `v1.10.26.0`). **1.11.0 is not a replay and a build fix: it asks for decisions.** A first try, kept as the local branch `feature/geth-1.11.0` (not pushed, "not for merge"), shows why.

- **Size:** 376 commits, 713 files; the replay of `v1.10.26-shh..v1.11.0-shh` conflicts in 188 files (about 560 hunks). Resolving the conflicts with our side ("ours") is not enough: the hunks of upstream which merge cleanly next to our files bring the refactors in without their other half, and the tree does not build (`go build ./...` fails with dozens of errors, one cluster per refactor, and each fix of a cluster showed the next).
- **The refactors which cause it** (each is a decision, none is a bug fix):
  - the transaction pool moves to `core/txpool` (**done in the node port, pull request of area A1**: the files are `core/txpool/txpool.go`, `list.go`, `journal.go`, `noncer.go`, `blacklist.go` with SmiloPay, the private-state rules and the permission checks; the errors which `core` itself returns, `ErrInsufficientSmiloPay` and `ErrInvalidGasPrice`, are in `core/error.go`; `core.SenderCacher` is exported as upstream's);
  - the Shanghai changes: `Header.WithdrawalsHash`, `types.Withdrawals`, the `Rules` and `Prepare` of the state with a timestamp, the opcode set; and the Merge: `consensus/beacon`, `eth/catalyst`, the JWT auth of `node`, `--authrpc`;
  - the preparation for the path-based trie storage (#26603: `trie.New(id, db)`, `StateTrieID`, `OpenStorageTrie(stateRoot, addrHash, root)`, `rawdb` accessors with a scheme, `core.NewBlockChain(db, cache, genesis, overrides, ...)`), which touches `trie`, `core/state`, `core/rawdb`, `eth/protocols/snap`, `light`, `les` and every test which makes a chain;
  - `eth/68` (`NewPooledTransactionHashesPacket68`), the `pebble` backend, `internal/version` (the build info replaces the linker flags `gitCommit` and `gitDate`), the removal of `puppeth`, `mobile` and the Java/ObjC bindings, `fsnotify` for the keystore.
- **What the vendored go-ethereum forces** (`vendor/` is bumped to 1.11.0 for the packages go-smilo takes from it): `common/prque` and `common/lru` are generic (every user in `core`, `eth`, `les`, `trie` changes: `prque.New[int64, T](...)`), the language level is 1.18 (`## explicit; go 1.18` for go-ethereum, `golang-set/v2` and `x/exp` vendored with `python3 -I .github/scripts/vendor-sync.py`), `rpc.DecimalOrHex` is gone.
- **What the first try took** (builds and vets clean): `accounts/abi` (integer decoding, `unpack.go`), `p2p` (discv5 packet changes, dnsdisc), `rpc` (ipc path length, client options), `signer`, `graphql`, `ethstats`, `ethdb/leveldb`, the downloader and LES queues and the LES pools with the generic `prque`, the trie sync queue, and the vendored module. Everything else in `core`, `trie`, `eth`, `les`, `light`, `miner`, `cmd`, `node`, `consensus` and `internal` is as in 1.10.26.
- **Port by area, not by release:** `replay-upstream.py -o '^<area>/' <clone> v1.10.26-shh..v1.11.0-shh`, then restore with `git checkout HEAD -- <dir>` what is not taken, and build after each area. After taking our side of a conflicted file read `git diff HEAD -- <file>`: it holds the clean hunks of upstream which do not fit.
- **The decision which cannot be avoided:** the releases after 1.11.0 (1.12 to 1.17: the path-based storage itself, the blob transactions of Cancun, Prague, the new tracing API, `core/stateless`) are built on the trie and state API of the preparation, on the transaction pool package and on the header fields. Taking them one by one as "1.10.26 plus the independent parts" leaves a node which is a release of 1.10.26 in everything which matters; taking them as they are means rewriting the private state (`core/state` with its second `StateDB`), the transaction pool (SmiloPay, private transactions), the header (Tendermint fields) and `NewBlockChain` (vault, consensus services) on top of each new API. That is a project of its own (weeks), not a replay per release.

## Check how an Autonity release relates to geth

```
git remote add geth https://github.com/ethereum/go-ethereum
git fetch --no-tags --filter=blob:none geth '+refs/tags/*:refs/gethtags/*'
git for-each-ref --merged <autonity tag> --format='%(refname:lstrip=2)' refs/gethtags | sort -V | tail
```

## Whisper: the `-shh` refs

**TLDR:** go-ethereum 1.9.21 removes whisper and go-smilo keeps it, so the replay runs between our own refs `vX-shh`, which are go-ethereum's `vX` plus the whisper files, and not between the plain tags.

- The ref of the step before already exists in the clone (`git tag -l '*shh*'`). Make the ref of the next release by applying the difference of the last one onto it:
  ```
  git diff --binary v1.10.4 v1.10.4-shh > shh.patch
  git worktree add --detach ../wt-shh v1.10.5
  cd ../wt-shh && git apply --3way --index ../shh.patch
  git commit -m "go-ethereum 1.10.5 with whisper" && git tag v1.10.5-shh
  ```
  A conflict is a place where the release touched what whisper uses (`cmd/utils`, `cmd/geth`, `internal/web3ext`): resolve it so that whisper stays, and check `git diff --stat v1.10.5 v1.10.5-shh` against the step before.
- Then `replay-upstream.py <clone> v1.10.4-shh..v1.10.5-shh`.
- go-ethereum may remove things whisper needs in the console: 1.10.5 drops the `shh` module with the others of `internal/web3ext`. Keep `ShhJs` and its line in `Modules` (`typeof shh` must be `object`).

## Each step

Branch from `master`, clone go-ethereum outside of go-smilo, then from the root of go-smilo:

```
python3 -I .github/scripts/replay-upstream.py -n /path/to/geth v1.9.8..v1.9.9   # count only
python3 -I .github/scripts/replay-upstream.py /path/to/geth v1.9.8..v1.9.9
```

- Read upstream's own commits before resolving: `git log v1.9.8..v1.9.9 -- <file>`. "Theirs" is wrong where go-smilo is ahead (`accounts/abi`, enode URLs) or on an older generation (`miner`, `les`).
- `KEPT`: upstream deleted a file which we had changed. Decide for each.
- `vendored`: not merged. Check that the vendored version has the change already (`vendor/modules.txt`). If it has not, move the module to the release you are merging: `GOFLAGS=-mod=mod go get github.com/ethereum/go-ethereum@v1.9.20`, change the version lines of `vendor/modules.txt`, and run `python3 -I .github/scripts/vendor-sync.py github.com/ethereum/go-ethereum v1.9.20`. It prints the files it changes. Do the same for what `go get` moved with it (`git diff go.mod`). Don't run `go mod tidy`, which moves the language version to 1.23, nor `go mod vendor`, which needs it.
- Vendored files which go-smilo does not take are in `.github/scripts/vendor-skip.txt` (the sync neither copies nor removes them). Keep it short and give the reason in the file.
- A new dependency may be vendored already. It still needs a line in `go.mod`, `## explicit` in `vendor/modules.txt`, and the same content as the official module.
- Then `go build` and `go vet` of all packages, which finds imports a resolution has doubled.
- Before the unit tests: `git submodule update --init src/blockchain/smilobft/tests/testdata`, or the vector tests pass without running anything.
- In `params/version.go`, set both `VersionPatch` and `SmiloVersionPatch`, and set `SmiloMinorPatch` to 0. Check with `go run ./src/blockchain/smilobft/cmd/geth version`.
- Start the chain as a background task of the session (not `nohup ... &` in a tool call, which was gone minutes later without a status file) and check that `status` has its first line before anything else.
- Fix the unit tests before the chain: run `go test` of the packages which failed (a first unit run lists them all) and start the verification chain only on a tree you will not touch again. A change of Go code during the chain makes its results about another tree.
- Compare both binaries by what they do, not only by their tests: `--help` (commands and flags), a config file both ways, a `--dev` data directory old, new, old, new, and the legacy flags by starting the node with them (`--rpc --rpcport N` must serve HTTP).
- Load a config file written by `dumpconfig` of the previous release in the new `geth`: `geth --config old.toml dumpconfig`. It must start.
- Read the commits of the next release for fixes of this one, and take those along: `git log v<this>..v<next> --format=%s`. 1.9.8 needed one from 1.9.9.
- Write down in the pull request what was left out.
- Where a release rewrites core files for upstream's own plans (1.10.14: the Merge in `core/headerchain.go`, `core/blockchain.go`, `eth/handler.go`), keep our file and port the independent commits one by one: `git log --oneline v<this>..v<next> -- <file>` names them. Compile errors lead you through a take-it-all merge one name at a time.
- Where a release rewrites a component, read upstream's later commits to those files, not only the next release: `git log v<this>..v1.10.16 -- <files>`. Take the fixes of what it brought in before releasing.
- Compare each package upstream rewrote with upstream's, file by file. The merge can miss what raises no conflict.
- A new `eth` protocol version goes into every table of `consensus/protocol.go`.
- Every network flag must start: `cmd/geth/presets_test.go`, `core/presets_test.go` and `consensus/e2e/sport_presets_blackbox_test.go`. A new check of the chain config applies to our presets too.
- State roots must not move: `core/state/state_roots_test.go` holds those of an earlier release. A new fork is the only reason to change them.
- Look closely where go-smilo differs from geth:
  - private state and blackbox
  - accounts also hold SmiloPay, so state roots differ from Ethereum's
  - the BFT engines and their hooks in `core`, `miner` and `eth`
  - the Autonity contract calls during block processing
- Check go-ethereum's security advisories against the new version, by their vulnerable range, not only by the version which fixes them. One can be about what the release brings in: CVE-2020-26242 (`MULMOD` with a modulus of 0 crashes block processing) hits 1.9.16 and 1.9.17 only, through version 1.1.0 of the `uint256` library. Releases 1.9.16 and 1.9.17 are only safe with `uint256` v1.1.1, which 1.9.18 adopted.
  `gh api '/repos/ethereum/go-ethereum/security-advisories?per_page=100&state=published' --jq '.[]|"\(.cve_id) \(.vulnerabilities[0].vulnerable_version_range)"'`
- Verify as for an [Autonity release](autonity-release.md), including the end to end and Docker tests.
- Write down every consensus or database format change. Existing chains need to know whether they can upgrade.

- The Merge chain code (go-ethereum 3038e480f, 1.10.14, never taken before): `core.ForkChoice`, `writeBlockWithState` only stores, `writeBlockAndSetHead` sets the head, `InsertBlockWithoutSetHead`, `SetCanonical`. chains without a terminal total difficulty decide the head by total difficulty as before.

- The Merge leaves (go-ethereum 1.11.0): `beacon/engine` (the Engine API types), `consensus.Merger`, `consensus/beacon` (wraps an engine without epochs, only when `TerminalTotalDifficulty` is set; `beacon.Wrap`), `eth/catalyst` (the Engine API, registered on the authenticated endpoint only for such a chain), the payload building of the miner (`worker.getSealingBlock`, beside the agents), and the authenticated RPC server (`--authrpc.*`, JWT, `golang-jwt/jwt/v4` in `vendor/`). No chain of go-smilo has a terminal total difficulty, so none of it runs there; the tests build a chain which has one.

- The trie database (go-ethereum 1.12.0 to 1.12.2, the area after the state API of 1.11.0): `trie.Database` is a wrapper over a backend (`trie/triedb/hashdb`, the old in-memory layer, the only one in use; `trie/triedb/pathdb`, the path-based store, is there as upstream has it and nothing starts it), `trie/trienode` (node sets), `trie/triestate` (the changes of a state transition: the old values of accounts and slots), `core/rawdb` state ids, trie journal and the state history freezer (`ResettableFreezer`). `trie.Trie` has `Get/Update/Delete` with errors and `MustGet/MustUpdate/...` without, `NodeIterator` returns an error, `Prove` has no `fromLevel`. `state.Database` takes addresses (`OpenStorageTrie(stateRoot, address, root)`, `ContractCode(address, hash)`), `StateDB.Commit(block, deleteEmptyObjects)` hands the changes to the trie database, `suicide` is called self-destruct. The account of go-smilo (SmiloPay, block number) is in `types.StateAccount`, `types.SlimAccount` and `types.FullAccount`, which took the place of `snapshot.Account`.
