# Proof of work (`pow`)

**TLDR:** real proof of work as a consensus engine: Ethash, or Etchash (the epoch length of ECIP-1099, the one of Ethereum Classic) from a fork block. It is the genesis key `pow`. Every header is checked: the seal, the difficulty, the time. A chain of proof of work is an Ethereum chain: `noSmiloPay` is required, `isSmilo` is refused. Not built: the chain config of Ethereum Classic (its block rewards, forks and difficulty rules) and a sync with its network: see issue #250 (track B). The engine was removed in v1.17.11.5 because nothing could start it (the default was a faker which accepted every block); it is back with a key which starts it, and with the bugs that were in the dead code fixed.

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
- **No test vector of a real Ethereum Classic block was found** (the etchash repositories have none): the code is tested against the numbers of the ECIP, not against a block of that chain. Do not claim compatibility with Ethereum Classic before a replay of its blocks passed.

## What is not done

- Ethereum Classic: its monetary policy (ECIP-1017 block rewards), difficulty without the bomb (ECIP-1041), uncle rewards, the fork schedule, the sync: issue #250 track B.
- A remote sealer (`eth_getWork`, `eth_submitWork`): not in the node. Only the CPU miner.
- A test with real datasets (1 GB): the tests use the test mode (tiny dataset) and a real cache of epoch 0 for the check of a header.
- The `eth_hashrate` of a chain with a terminal total difficulty (the beacon engine does not forward it).
- Flood tests of the header path: a header needs a known parent, so the epoch and the difficulty are not chosen by the sender, and a bad seal drops the peer (read in the code, not tested under load).

## Tests

- `consensus/ethash`: the algorithm and the test mode, the epoch length at the fork block (the numbers of the ECIP: epoch 390 of 30000 blocks is epoch 195 of 60000), the seed hash, the keys of the caches across the fork, the removal of old files of both lengths, the seal of a header with a base fee, the real engine refuses an unsealed header of an `isSmilo` chain.
- `eth`: the key `pow` is the real engine whatever the node `PowMode` is, the protocol has no eth/69, the chains it refuses, one engine only.
- `params`: the config, `CheckPoW`, the fork block compatibility.
