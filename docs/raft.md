# Raft consensus

> **WARNING: RAFT IS NOT BYZANTINE FAULT TOLERANT.** One leader decides the order of the blocks. A leader (or any member) which lies, is hacked, or is run by a dishonest party can write any history it wants, and no other member can detect or prove it. Use this engine only when every member belongs to ONE operator who trusts all of them. Never use it for a consortium of parties who do not trust each other, and never present the chain as "decentralised". The node says so in its log at the start and in `raft_cluster`.

**TLDR:** `raft` is a crash fault tolerant engine for a cluster of one operator: a leader which the members elect orders the blocks through the Raft log (the library `go.etcd.io/raft/v3`), a block is final when a majority of the members has it in its log, there are no forks. It is chosen by the `raft` key of the genesis config. The members are the ones of the genesis: they cannot be added or removed yet (see "What is not done").

## Switch it on

```
{
  "config": {
    "chainId": 2017,
    "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
    "byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
    "isSmilo": true, "isGas": true, "isGasRefunded": true,
    "raft": {
      "members": ["0x<address of the node key of member 1>", "0x<member 2>", "0x<member 3>"],
      "block-period": 1, "tick-ms": 200, "election-ticks": 10
    }
  },
  "extraData": "0x<97 zero bytes: 194 zeros>",
  "mixHash": "0x000000000000000000000000000000000000000000000000536d696c6f2052616674",
  "difficulty": "0x1",
  "gasLimit": "0x20000000",
  "alloc": {}
}
```

- `members`: the addresses of the node keys. One member, or three or more: two members are refused (a cluster of two survives no failure, so it is worse than one). The Raft id of a member is its place in the list, from 1, and never changes.
- `block-period`: the least number of seconds between two blocks (default 1). Blocks are made every period, empty or not.
- `tick-ms` and `election-ticks`: the clock of the library, in milliseconds and in ticks (defaults 200 and 10: a member stands for election after about 2 seconds without a leader). They are not rules of the chain: every member may have others, but the members which differ elect at different speeds.
- `extraData` is 97 bytes (the genesis block is not checked, but keep the length of the other headers); `mixHash` must be the Raft digest above (it tells the node the header is a Raft header).
- **Every member starts with `--mine` and its key as the node key.** A member which does not mine does not run the engine: it counts for the majority and never answers, so the cluster may stop with one of three such members down.
- The members find each other through static or trusted peers (the peer dropper can drop a peer which is not static or trusted). Raft messages go over the capability `raft/1`, next to `eth`.
- A genesis which names `raft` and another engine is refused by the node.
- The log of the node is the directory `raft` of its data directory. Keep it (and back it up with the chain).

## How it works

**TLDR:** the Raft log is the order of the blocks; the chain is what the log is applied to.

```
leader      the member elected by the library (PreVote and CheckQuorum on): it signs the block which its miner built
            and proposes it to the log
log         a block is committed when a majority of members has it; every member applies the committed entries in order
apply       the block is inserted when it is on the head of the chain; a block at a height which has one, or on another
            parent, is dropped, the same on every member
```

- The signature is in the extra data (32 bytes of vanity, 65 of signature, as Clique); the coinbase is the signer, and the signer is a member. The hash of a block includes its signature.
- `Seal` waits on every member (the miner builds again only when the head moves), the leader proposes, and proposes again after a change of term or ten seconds without a commit. It never gives a block to the miner: the apply loop is the only code which writes blocks. The leader executes its own block twice.
- Two leaders can propose at one height (after a change): the log orders them, the first one is applied, the second one is dropped on every member.
- A block which does not pass the rules (header, body, state) is dropped by every member alike, after three tries (an error of the machine, such as the clock or the disk, is tried again for as long as it lasts: it must not make members disagree).
- The log keeps the last 1024 applied entries and cuts the rest. A snapshot has no blocks: a member which is further behind gets only the index, and its blocks come through the normal sync of the node (the members must be eth peers). Until then its apply loop waits at the first block it cannot put on the head.
- The log is a file of our own (`raft/raft.wal`): records with a checksum of their length and of their body, written to disk before a message leaves. A last record which the file ends inside, or zeros at the end, are a torn write and are cut at the start; any other record which does not read, in the middle or with a wrong header, is refused (the node does not start: it says "failed" in `raft_role` and the error in `raft_cluster`), because the records behind it are promises of the node.
- The signature of a block has one form only (v 0 or 1, s in the lower half): the other form of a signature can be made by anyone from a signed block and would be a second block of the same height.
- **A node which has blocks and no log does not start** (it would forget what it promised, and the cluster can lose blocks). Restore the directory `raft` from a backup. If you accept the risk, create the empty file `raft/rejoin` and start again.
- RPC `raft_role` (leader, follower, observer, stopped), `raft_leader`, `raft_cluster`.

## Run it in archive mode

**Start every member with `--gcmode archive`.** The node writes the state of its chain to disk only now and then, and after a crash its head can be far behind what the Raft log applied. The log keeps the last 1024 to 2048 entries, so a head which is further behind than that cannot be caught up from the log: it needs the sync of the node, and a one-member cluster, or a cluster whose members all crashed together, has nobody to sync from. In archive mode the state of every block is on disk and the head is where it was. Both are tested on a real blockchain (`TestHeadAfterACrash`: the head goes back with the default settings, not in archive mode).

## What the members trust each other with

- A member can sign two different blocks for one height and send the second to the others by the normal block broadcast of the node: nothing in the engine stops that, and the chain of a node which takes it can differ from the log (every later block of the log is then dropped as "not on the head"). Raft is for one operator: this is the trust model, not a bug to fix.
- A member which sends a heartbeat with a commit index beyond the log can make the library of another member panic.
- **Clocks.** A block is valid if its time is at least the time of its parent plus the period: there is no check against the clock, because members must agree on every block whenever they apply it. A member with a clock ahead by D seconds which leads makes a block D seconds ahead, and the chain makes no block until that time. Keep the clocks of the members in time (NTP) and within the period.

## What is not done

- **No change of the members.** The members of the genesis are the cluster for good. Adding, removing and replacing a member (with learners, promotion and the rule that ids are never reused), and a transfer of the leadership, are not built: this is why the issue #229 stays open.
- **Sub-second blocks and the "no block without a transaction" mode.** Blocks are made every `block-period` seconds.
- **Blocks above about 8 MiB.** A block travels in one message of the eth protocol (10 MiB at most): the leader refuses a bigger block, and the miner builds none (7 MiB of transactions at most).
- **The log is sized by the number of blocks, not by their bytes.** A node keeps up to about 3000 of the last blocks in memory and in `raft.wal`: with blocks of the largest size that is over 20 GB. Not measured.
- **A node which is not a member** follows the chain through the normal sync, a few seconds after the members (the engine does not announce its blocks).
- **A member which is behind by more than the window needs the sync of the node** to go on: this is by design, not tested with a real downloader (the tests do it by hand).
- **Light clients** can check one signature of a member only.
- **No accountability**: nothing detects a member which lies.
- Not tested with a power loss during a write of the log, with a disk which lies about `fsync`, or with clocks which differ by more than a period.
