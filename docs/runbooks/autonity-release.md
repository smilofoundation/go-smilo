# Port an Autonity release

**TLDR:** one release, one pull request, one tag. Port Autonity's own changes commit by commit, verify, merge, tag.

Read the [upgrade gotchas](../upgrade-gotchas.md) first.

## Which releases

- Finished releases only. Skip tags marked alpha, internal, dev, pre or testnet (such as `-bakerloo`).
- In order, without gaps.
- Later releases are built on a much newer go-ethereum than go-smilo. Read [Sync with go-ethereum](geth-sync.md) first.

## 1. Look at the release

Clone upstream outside of go-smilo. It is only read.

```
git clone --filter=blob:none --no-checkout https://github.com/autonity/autonity /path/to/autonity
cd /path/to/autonity
git log --first-parent --reverse --format='%h %s' v0.7.0..v0.7.1
git diff --stat v0.7.0 v0.7.1
```

- Separate the commits which are Autonity's own from merges of go-ethereum. The latter belong to the geth sync.
- Check that the release descends from the one before: `git merge-base --is-ancestor <previous> <release>`. `v0.13.0` and `v1.1.1` do not.
- Decide per commit whether it applies. Write down why one does not.

## 2. Port

A release whose commits rewrite each other (0.12.0 does) is ported **by area from the net diff**, not commit by commit: `replay-upstream.py <clone> <from>..<to> -o '<regexp of the paths>'`, one go-smilo commit per area, naming the upstream commits it covers. Read from a gofmt-normalized copy of both tags (a scratch repository with two commits, `gofmt -w` on every Go file), or the formatting changes double the conflicts. Where our file is close to upstream's old one, take upstream's new file and re-apply our differences; where it is far, take ours and apply the semantic changes by hand. Read `git diff HEAD` of every file afterwards: the hunks which did not conflict are merged in anyway (see the gotchas).

Branch from `master`, then apply the commits in order, from the root of go-smilo:

```
python3 -I .github/scripts/replay-upstream.py /path/to/autonity <commit>
```

- The script does a three-way merge per file and maps paths and imports. It leaves conflict markers.
- Resolve, build, test, and commit each upstream commit on its own. Name the upstream commit in the message, without `#` numbers, which GitHub would link.
- Upstream may use APIs of a newer go-ethereum. Adapt to ours.
- The replay also **deletes** the files upstream deleted or moved, ours included (0.14.0 took five live tests of `consensus/test`): read `git status --short | grep '^ D'` and put back what go-smilo still uses.
- Do not copy what would hurt go-smilo. Examples so far: removing `geth init`, skipping tests which pass here, stopping the node when metrics fail.
- Check upstream's change for bugs too. 0.7.0 recorded no economic metrics and could hang a new RPC.
- Look at what upstream did to the same files later: `git log <release>..develop -- <file>`.
- Upstream knows nothing of SmiloPay. Don't take over a fee or staking rule without checking [Fees and SmiloPay](../fees.md), which also lists what is decided and not built yet.

## 3. The contract, if `autonity/solidity` changed

- The compiler version is `SOLC_VERSION` in upstream's `Makefile`.
- Check the toolchain first: rebuild the previous release and compare with the embedded bytecode. They must be equal apart from the metadata hash at the end.

```
docker run --rm --network none -v <contracts>:/src:ro -v <out>:/out -w /src \
  ethereum/solc:<version> --overwrite --abi --bin -o /out /src/Autonity.sol
```

- Copy the new sources into the contract package and embed bytecode and ABI in `cmn/acdefault/default.go`.
- Regenerate the test client: `go run ./src/blockchain/smilobft/cmd/abigen --abi <abi> --pkg test --type Autonity --out src/blockchain/smilobft/consensus/test/ac_go_binding_gen_test.go`
  Use go-smilo's own abigen: the binding of Autonity's abigen does not unpack into go-smilo's `abi` (`cannot unmarshal *big.Int in to []interface {}`).
- Rename the package to `autonity_tendermint_<version>` and set `AutonityVersionTendermint`.
- `contract_test.go` in that package must pass: it deploys the contract and runs the contract functions the node uses, including an upgrade. Add any new one to it.
- State whether a chain with the previous contract can be upgraded.

## 4. Security

- List go-ethereum's advisories and check which apply to our code:

```
gh api '/repos/ethereum/go-ethereum/security-advisories?per_page=100&state=published'
```

- Port those fixed in the go-ethereum version of the release, with a test which fails without the fix.

## 5. Versions

In `params/version.go`: `AutonityVersion*` and `SmiloMinorPatch`. See [Releases and tags](../releases.md).

## 6. Verify

- All commands under "Tests" in `CLAUDE.md` (the live consensus tests too). CI runs them all.
- Check `go.mod`'s language version (1.15): `any`, generics and later library functions in replayed code do not compile.
- A change of the genesis format of the contract changes three places which write one by hand: `consensus/test` (`makeGenesis`), `consensus/e2e` (`writeGenesis`) and, in the regression repository, `src/container/tendermint.go`. A test which stops a node for good needs `hookStopNodeForever`.
- Ask what an old node and a new one share: a change of the header encoding or of the contract means an old network cannot be upgraded in place, and a mixed network of old and new binaries is not a test (say so in the pull request).
- Add tests for what the release changes, including a Docker spec in the regression repository for new behaviour a user can see.
- Make sure a new test fails without the change it covers.
- After the replay, diff every non test file of the engine against the upstream file of the new tag (mapped to our imports and with `any` and generics taken out): each difference is a go-smilo difference you can name, or a bug of the merge. 0.13.0 had a safety branch dropped (`ErrAlreadyHaveBlock`) and a call duplicated (`RegisterEthService`) in files which merged without a conflict.
- A new dependency with C sources (`blst`) is vendored by hand (`.github/scripts/vendor-blst.sh`), needs cgo in the Docker and CI builds, and its version must also be pinned in `build/regression.mod`.
- Compare what the binary offers with the last release, not only what the tests say: `geth help`, `geth --help` (the flags of the earlier releases are kept for the engines which do not change: `--nodekey`), `geth dumpconfig` keys (`configkeys_test.go`).
- Time `geth --dev` against the last release: a second network service started for every chain once added two seconds.
- Check what a replayed test really runs: upstream skips some (`ok` after 0s is a skip) and a test with a hook which never fires passes. Make it count the events it is meant to see.
- Run a network of two validators and one with a validator outside of the committee, not only five validators: peer permissioning and committee changes show there.
- A new bug in one consensus engine: reproduce it in each of the others too.
- A test which fails once and passes the next time is a bug until you have found why.
- Never skip or weaken a test to get a release through. If one stays broken, say so in the pull request.

## 7. Merge, tag and release

- Open the pull request: what was ported, what was left out and why, behaviour changes.
- Merge the regression repository's branch first, if there is one.
- When `ci` passes, merge the tested commit: `gh pr merge <n> --merge --match-head-commit <sha>`.
- `gh pr edit` fails here, so describe the change in the merge commit: `--subject` and `--body`.
- Wait for the run on `master`, then tag the merge commit:

```
git tag -a v<geth>.<n> <merge commit> -m "go-smilo v<geth>.<n>: Autonity <version> (geth <geth>)"
git push origin v<geth>.<n>
```

Every tag gets a GitHub release:

```
gh release create v<geth>.<n> --verify-tag --latest --notes-file <notes.md> \
  --title "Smilodon PoS - Autonity <version> (GETH <geth>)"
```

- The notes say what changed, what an upgrade needs to know, and the known issues of that very commit.
- Check each statement against the tagged commit, not against `master`.
- Add a flaw found now to the known issues of the earlier releases which have it, and say which release fixes it.
- Releases up to `v1.9.7.1` carry cross compiled binaries. Later ones have none so far.
