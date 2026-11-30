# Sync with go-ethereum

**TLDR:** go-smilo's node code is based on go-ethereum 1.9.7. Autonity 0.10.1 and later are based on 1.10.16, so this sync comes before porting them. Take go-ethereum one patch release at a time. No step has been finished yet.

Read the [upgrade gotchas](../upgrade-gotchas.md) first.

## Where things stand (checked 2026-11-30)

- go-smilo node code: geth 1.9.7, Quorum 2.6.0 (`params/version.go`).
- Vendored go-ethereum packages (`common`, `crypto`, `rlp` and so on): 1.9.15 (`vendor/modules.txt`).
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
- Vendored go-ethereum packages are at 1.9.15 already. Check `vendor/modules.txt` before changing them.

## Check how an Autonity release relates to geth

```
git remote add geth https://github.com/ethereum/go-ethereum
git fetch --no-tags --filter=blob:none geth '+refs/tags/*:refs/gethtags/*'
git for-each-ref --merged <autonity tag> --format='%(refname:lstrip=2)' refs/gethtags | sort -V | tail
```

## Each step

- Three-way merge per file: base is the previous upstream release, theirs the next, ours go-smilo. `.github/scripts/replay-upstream.py` shows the method, its path mapping is for Autonity.
- Update the vendored packages together with `vendor/modules.txt`, and the `go` line of `go.mod` if upstream needs it.
- Look closely where go-smilo differs from geth:
  - private state and blackbox
  - accounts also hold SmiloPay, so state roots differ from Ethereum's
  - the BFT engines and their hooks in `core`, `miner` and `eth`
  - the Autonity contract calls during block processing
- Check go-ethereum's security advisories up to the new version.
- Verify as for an [Autonity release](autonity-release.md), including the end to end and Docker tests.
- Write down every consensus or database format change. Existing chains need to know whether they can upgrade.
