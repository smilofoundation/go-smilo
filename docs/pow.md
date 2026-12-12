# Proof of work (`pow`)

**TLDR:** real proof of work as a consensus engine: Ethash, or Etchash (the epoch length of ECIP-1099, the one of Ethereum Classic) from a fork block. It is the genesis key `pow`. Every header is checked: the seal, the difficulty, the time. A chain of proof of work is an Ethereum chain: `noSmiloPay` is required, `isSmilo` is refused. It has the rules of Ethereum Classic as an option (`pow.classic`, `--classic`, `--mordor`): see the section below for what was checked against the real chains, and how far the syncs went. The engine was removed in v1.17.11.5 because nothing could start it (the default was a faker which accepted every block); it is back with a key which starts it, and with the bugs that were in the dead code fixed.

## Switch it on

```
{
  "config": {
    "chainId": 2018,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "noSmiloPay": true,
    "pow": { "ecip1099Block": null }
  },
  "difficulty": "0x20000",
  "gasLimit": "0x1c9c380",
  "alloc": {}
}
```

- `pow.ecip1099Block`: the fork block of Etchash. Null or absent: Ethash, epochs of 30000 blocks for ever. A number: from that block an epoch has 60000 blocks (Ethereum Classic mainnet 11,700,000, Mordor 2,520,000); it must be a multiple of 60000, the start of an epoch. It is a fork of the chain: a node refuses a config which moves it once the chain is past it.
- `noSmiloPay: true` is required: with SmiloPay the miner gets no fee and the fees of the transactions are in a currency which proof of work does not mint. `geth init` sets `isSmilo` to false for such a chain (as for every chain with `noSmiloPay`); a node refuses to start with a stored config of `pow` which has `isSmilo` true.
- The difficulty of the genesis is at least 131072. The rules of the difficulty are those of the forks of the config (homestead, byzantium, constantinople, muir glacier, london); Arrow Glacier and Gray Glacier are not there, so a chain which runs past block 9.7 million with the bomb of London gets slow.
- A genesis which names `pow` and another engine is refused by the node.
- Mine with `--mine --miner.etherbase <address> --miner.threads <n>`. The node mines with the CPU. **The first dataset is about 1 GB (2.6 GB at the epoch of the fork of Etchash on Ethereum Classic) and takes a while to make**, and stopping the miner waits for it. The caches (about 16 MB at the start, 128 KB more for each epoch) and the datasets go to the directories of the node config (`Ethash.CacheDir`, `Ethash.DatasetDir`): `geth makecache <block> <dir> [etchash fork block]` and `geth makedag ...` make them before.
- The node speaks eth/68 only on such a chain, not eth/69: the status of eth/69 has no total difficulty, which the sync of a chain of proof of work needs.
- A developer network can use the tiny dataset: `PowMode = 2` in the config file of the node (`[Eth]`). The seals are searched and checked, but there is no security in them: the node says so.
- `debug.seedHash(n)` is the seed of the epoch of block `n` (the epoch of the chain, not the block number divided by 30000).

## What Etchash changes (ECIP-1099)

- The epoch has 60000 blocks from the fork block, instead of 30000. The epoch number is the block number divided by the epoch length, and the sizes of the cache and the dataset come from the epoch number, so they grow half as fast.
- The seed of an epoch keeps counting in 30000 blocks (`seedHash` hashes `2 x epoch` times for an epoch of 60000): the seeds do not overlap.
- The caches and datasets are kept by (epoch, length), and their files are named `cache-R23-<length>-<epoch>-<seed>`: the epoch 195 of 30000 blocks and the one of 60000 blocks are different things.
- The seals of real blocks of Ethereum Classic (8 headers before and after the fork block, from two public RPC endpoints) verify with Etchash, and the post-fork ones do not with Ethash epochs (`consensus/ethash/etc_vectors_test.go`).

## Ethereum Classic (`pow.classic`, `--classic`, `--mordor`)

ETC took parts of the Ethereum forks and has rules of its own, so a chain of ETC is a `pow` chain with a section `pow.classic`. `geth --classic` and `geth --mordor` start the main network and the test network with their built-in genesis, config, bootnodes and DNS discovery (`all.classic.etcdisco.net`, `all.mordor.etcdisco.net`); the datadir is `classic` or `mordor`, the network id 1 or 7.

```
"config": {
  "chainId": 61, "noSmiloPay": true,
  "homesteadBlock": 1150000, "eip150Block": 2500000, "eip155Block": 3000000, "eip158Block": 8772000,
  "byzantiumBlock": 8772000, "constantinopleBlock": 9573000, "petersburgBlock": 9573000,
  "istanbulBlock": 10500839, "berlinBlock": 13189133,
  "pow": {
    "ecip1099Block": 11700000,
    "classic": {
      "eip160Block": 3000000, "ecip1010PauseBlock": 3000000, "ecip1010Length": 2000000,
      "ecip1017Block": 5000000, "ecip1017EraRounds": 5000000, "ecip1041Block": 5900000,
      "eip3529Block": 14525000, "eip3541Block": 14525000,
      "eip3651Block": 19250000, "eip3855Block": 19250000, "eip3860Block": 19250000
    }
  }
}
```
- The forks which are the same as Ethereum's are in the top level. `pow.classic` has what is different:
  - `eip160Block`: the price of EXP, before the empty accounts of EIP-161/170 (`eip158Block`).
  - `ecip1010PauseBlock` and `ecip1010Length`: the difficulty bomb stops for a length of blocks; `ecip1041Block`: the bomb is removed.
  - `ecip1017Block` and `ecip1017EraRounds`: the block reward falls by a fifth every era (5 ETC, 4, 3.2, ...; the eras are 5,000,000 blocks on the main network and 2,000,000 on Mordor); the uncle rewards change.
  - `eip3529Block`, `eip3541Block` (Mystique): of London only the smaller refunds and the refusal of code which starts with 0xEF. No base fee, no BASEFEE.
  - `eip3651Block`, `eip3855Block`, `eip3860Block` (Spiral): of Shanghai only the warm coinbase, PUSH0 and the limit of the initcode. No withdrawals.
- `CheckPoW` refuses a classic chain with `londonBlock`, `shanghaiTime`, `cancunTime`, `pragueTime`, `mergeNetsplitBlock` or a terminal total difficulty, with the rules of Mystique or Spiral before Berlin, `eip160Block` after `eip158Block`, an era or a pause without its length, and `petersburgBlock` not set (EIP-1283 is not in ETC: set it to the block of `constantinopleBlock`).
- A node refuses a stored config whose rules moved when the chain is past them (`checkCompatible`).
- The jump table of ETC is made from the Berlin one with the EIPs added one by one (the Merge table has PREVRANDAO in place of DIFFICULTY, London has BASEFEE: neither is a base). The chains of every other kind get the same tables as before (`TestBundleInstructionSetsUnchanged`).
- The fork id of ETC and Mordor is the one of core-geth: all 42 + 23 rows of its tests pass (`core/genesis_classic_test.go`). The forks of the section are in the id (`core/forkid`).
- Core-geth genesis files cannot be used as they are: they name the forks `ecip1017FBlock`, `eip3529FBlock`..., this node `pow.classic.ecip1017Block`.
- Not implemented: **ECBP-1100 (MESS)**, the rule of the choice of the chain which ETC had from 11,380,000 (Mordor 2,380,000) to 19,250,000 (Mordor 10,400,000) against deep reorganisations. It is not a rule of the validity of a block, so the canonical chain syncs without it, but a node which follows the head accepts a deep reorganisation which MESS refused. EIP-6049 (a deprecation of SELFDESTRUCT) changes nothing.

## How it was verified

- Offline against the real chains: the difficulty of 886 blocks, the rewards of 114 blocks (balances of archive nodes), the two genesis hashes, the 42 + 23 fork ids of core-geth, the seals of 8 real ETC headers, the required block hashes (see Tests).
- Live: full syncs from genesis through real peers (`geth --mordor --syncmode full`, `geth --classic --syncmode full`): every block is executed and checked against the header (seal, difficulty, state root, receipts). The blocks they reached, and the date, are in the release notes of `v1.17.11.10` and the pull request: a sync of ETC mainnet takes days, so it does not reach the head in a release.
- The live groups of the consensus tests, the e2e and the Docker specs (`SFS-POW-01`, `02`, `SFS-CLASSIC-01`) ran on the head of the pull request.

## What is not done

- A remote sealer (`eth_getWork`, `eth_submitWork`): not in the node. Only the CPU miner.
- **Snap sync of Ethereum Classic is not a goal** (it would need all bodies and receipts, and it runs no EVM): the acceptance is full sync. The default `--syncmode` of the node is `snap`: use `--syncmode full` for `--classic` and `--mordor` until a snap sync of them is tested (on Mordor it started and reached its first third in a review run; not completed, not tested on ETC).
- `geth dumpgenesis` prints the genesis and then exits with an error and "no network preset provided" (the same on master: the command takes one preset only).
- A test with real datasets (1 GB): the tests use the test mode (tiny dataset) and a real cache of epoch 0 for the check of a header.
- The `eth_hashrate` of a chain with a terminal total difficulty (the beacon engine does not forward it).
- Flood tests of the header path: a header needs a known parent, so the epoch and the difficulty are not chosen by the sender, and a bad seal drops the peer (read in the code, not tested under load).

## Tests

- `consensus/ethash`: the algorithm and the test mode, the epoch length at the fork block (the numbers of the ECIP: epoch 390 of 30000 blocks is epoch 195 of 60000), the seed hash, the keys of the caches across the fork, the removal of old files of both lengths, the seal of a header with a base fee, the real engine refuses an unsealed header of an `isSmilo` chain.
- `eth`: the key `pow` is the real engine whatever the node `PowMode` is, the protocol has no eth/69, the chains it refuses, one engine only.
- `params`: the config, `CheckPoW`, the fork block compatibility.
- `core`: the genesis hashes and the 42 + 23 fork ids of ETC and Mordor, a chain with the rules of ETC through the state processor, the EVM rules of Mystique and Spiral with gas worked out by hand (refund cap, 0xEF code by creation, CREATE and CREATE2, warm coinbase, PUSH0, initcode gas and limit).
- `consensus/ethash/classic_test.go`: the difficulty of 886 real blocks (577 ETC, 309 Mordor) around every fork and the real numbers of the eras, the rewards of 114 real blocks (64 ETC with 18 with uncles, 50 Mordor with 10), the table of ECIP-1017. The data are in `testdata/`, fetched on 2026-12-12 by `docs/local/scripts/etc-vectors*.py` and `etc-rewards.py`.
- `core/vm`: the tables of ETC by block, and the tables of every other chain as before.
- `consensus/e2e` (`TestClassicNetwork`) and the Docker spec `SFS-CLASSIC-01`: nodes with the classic rules, a creation with PUSH0 fails before the Spiral block and runs after it.
