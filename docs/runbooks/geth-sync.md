# Sync with go-ethereum

**TLDR:** go-smilo's node code is based on go-ethereum 1.9.7. Autonity 0.10.1 and later are based on 1.10.16, so this sync should come before porting them. The procedure below has not been run yet.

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

## Proposed path

**TLDR:** let Quorum's merges do the hard part as far as they go, then follow geth directly.

- Step 1: Quorum 21.4.0 (geth 1.9.20)
- Step 2: Quorum 21.10.0 (geth 1.9.25)
- Step 3: Quorum 22.4.0, then 23.4.0 (geth 1.10.3)
- Step 4: geth 1.10.3 to 1.10.16, from the go-ethereum repository

Quorum already merged geth with private state, which go-smilo shares. One step is one pull request and one tag, `v<geth>.0`.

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
