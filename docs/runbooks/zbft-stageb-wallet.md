# ZBFT stage B: the wallet

**TLDR:** a holder of a seat or a value note makes its own proofs, away from the node, with `stagebwallet` (module `go-smilo-stageb-circuit`, package `wallet`). It reads the public data of the chain over RPC (every leaf of the note tree and every record of the closed verdict lists, so the node cannot tell which note it is about), proves with the proving keys of the ceremony, and writes the data of the transaction. It never sends a transaction: the sender of the transaction is the **relayer** (the one the proof names and who is paid the fee), so the holder signs and sends the data with an account of its own, and the seat key of a registration is made by the node's tool `smiloutils zbftstageb`. Built and tested against the node's real ledger and verifier (`TestWalletScenarioIsAcceptedByTheLedger`: a deposit, a registration, an exit, a bond and an unshield with real Groth16 proofs); run through a live network of four validators in `TestZBFTStageBLiveProofs` (task 9a of #252: five registrations which make a rotation, a deposit, an exit, a bond, an unshield, with test keys); a chain with a ceremony and real parties has not been run.

## What the wallet reads from the node (namespace `zbft`)

- `zbft_getStageB(at)`: the numbers of the proofs (domain, seat size, seat floor, relay fee, the term of the next block, the term a registration is for, the judged count and the accumulator, the note count and root), the window of the registration, the settlement under way and the gas of each operation. **Use this gas** as the gas LIMIT of the transaction (the cost of the operation with its intrinsic gas at the most it can be, 68 gas a byte of the data: what is not used comes back): a transaction without a gas limit gets 90,000, which no operation fits, and one with the cost of the operation alone is short by its intrinsic gas (the first live run found it). Every answer says its block number and hash.
- `zbft_getGenesisNotes()`: the genesis notes, the first leaves of the tree (no log tells of them).
- `eth_getLogs` on the reserved account `0x…5a42` with the topic `StageBLeaf(uint64,bytes32)` (`0xe5da40c4…0771`): the index is the second topic, the commitment the data.
- `zbft_getVerdictRecords(term, from, count, at)`: at most 256 records a page. `complete` and `root` are set when the list is closed.
- `zbft_getVerdictRoots(from, count, at)`: the roots of the closed lists (the leaves of the accumulator).
- `zbft_isKnownNoteRoot(root, at)`: whether the node accepts a root in a proof (a root of the ring of the sealed roots).
- There is **no** method which takes a note, a nullifier or a seat: asking a node whether a nullifier is spent would tell it which seat is about to be spent. The wallet does not read the nullifier logs either (it reads the leaf logs only), so it **cannot tell that a note is already spent**: a transaction which spends a spent note is refused by the chain (the nullifier is in the tree of nullifiers). Keep track of which note files are spent.

`stagebwallet fetch -rpc URL -out chain.json` reads the numbers and the record pages at **one block** (it names the block hash in those calls: a node which answers with another block, or a list which is not closed, is refused). The genesis notes and the leaf logs are asked by block number, up to the block read, and what protects them is the check afterwards, which does not trust the node: the leaves of the logs are contiguous from the genesis count, come from the staking account, are not logs of a block which left the chain, the tree they make has the root the node says, the lists make the accumulator the node says, and the node accepts the root (a chain file whose root the node does not know is not written). The counts the node states are bounded by the trees of the chain (2^32 notes, 2^16 terms, 2^16 records of a list), and `-timeout` (30 minutes) bounds the whole read.

## The flow of a holder

```
# a key is used ONCE: the chain refuses a seal address or a BLS key it has seen (ErrSealUsed, ErrKeyUsed).
# Make a new key for the genesis and for every registration; the wallet refuses a key the note carries or has carried.
smiloutils zbftstageb keygen --out key0.json                      # the key of the term 0 (seal key and BLS key): secrets, mode 0600

# A. a seat of the genesis (only when the genesis is written): the seat holds the key of key0.json
stagebwallet genesis-seat -seat-size N -key key0.json -note-out seat0.json -out commit.txt
smiloutils zbftstageb genesis-note --key key0.json --chain-id ID --commit $(cat commit.txt) --out note.json   # one entry of config.zbft.stage-b.notes

# B. a seat made by a deposit (after the genesis); the seat holds no key yet and registers one
stagebwallet fetch -rpc http://node:8545 -out chain.json
stagebwallet deposit -chain chain.json -keys PKDIR -origin 0xSENDER -nonce N -note-out seat0.json -out deposit.hex
      # send deposit.hex from 0xSENDER with nonce N, value = one seat, to 0x…5a42, with the gas of zbft_getStageB
stagebwallet fetch ...                                            # the new leaf is on the chain

# C. every term: register a NEW key (it spends the note and writes the next note: use a new file each time)
smiloutils zbftstageb keygen --out key1.json
stagebwallet register -chain chain.json -keys PKDIR -note seat0.json -key key1.json -term T -relayer 0xSENDER -note-out seat1.json -out prepared.json
smiloutils zbftstageb register-calldata --key key1.json --chain-id ID --prepared prepared.json --out register.hex
      # send register.hex from 0xSENDER; seat0.json is spent from then on, seat1.json is the seat

# D. leave and come back (each spends a note and writes a new one: new file names)
stagebwallet exit     -chain chain.json -keys PKDIR -note seat1.json  -relayer 0xSENDER -note-out value1.json -out exit.hex
stagebwallet bond     -chain chain.json -keys PKDIR -note value1.json -relayer 0xSENDER -note-out seat2.json -change-out change2.json -out bond.hex
stagebwallet unshield -chain chain.json -keys PKDIR -note value1.json -amount N -to 0xADDR -relayer 0xSENDER -note-out rest1.json -out unshield.hex
      # bond and unshield are two ways to spend value1.json: do one of them
```

- A note file holds the secret that spends it (`nk`): it is written with mode 0600, never overwritten, and **not encrypted**. Lose it and the seat or the coin is gone; copy it and the copy can spend it.
- `-count N` proves at the root of the first N leaves (0 = the newest). N must be the count at the end of a block (a root the chain sealed): no RPC lists those counts, so use the default; a root which has left the ring of the sealed roots is refused by the chain (`ErrRoot`): fetch again.
- The key of a registration (`key1.json`) and its two proofs are the node's tool's: the seal signature and the proof of possession of the BLS key cover the nullifier, the new commitment and the **relayer**, so the transaction must be sent by the relayer named when the proof was made.

## A test chain (no ceremony)

- `go run ./cmd/devkeys DIR` in the circuit module makes `<circuit>.pk`, `<circuit>.vk`, `<circuit>.nodevk` and `genesis-keys.json` (the `keys` object of the `stage-b` section of the genesis) for the five circuits in about ten seconds, from one party. **Whoever runs it can forge a proof under the keys: never for a chain which holds value or which anyone else can reach.** `ceremony check` refuses them (they have no transcript). It never writes over a file.
- `stagebwallet genesis-seat -no-key` makes a seat of the genesis which holds no key (both slots empty; the genesis entry is the commitment alone). It sits out the term 0 and registers a key later, or exits once the verdict list of the term of its birth is closed. A seat and a key are not tied together: any seat registers any key, which is how a test registers the keys of its nodes.
- The live test (`consensus/e2e/zbft_stageb_live_test.go`) is the worked example: it builds the two tools, makes the keys and the genesis, and runs the flow below with real transactions.

## What the proofs depend on, and what makes one go stale

- **A deposit** names its sender (the origin), the **nonce inside the transaction** and its index among the deposits of the transaction (a deposit which fails inside the operation still takes its index: send one deposit in a transaction, from an account and not a contract) and the **term of the block which includes it**: a transaction included after a term boundary fails (`reg-margin` keeps deposits out of the last blocks of a window); prove again. `eth_estimateGas` of a deposit without the nonce simulates with the nonce 0 and a wrong rho: use the gas of `zbft_getStageB`.
- **A bond** names the term of the block which includes it the same way.
- **Every proof** names the domain (the chain), the relayer, the fee, and for register, exit the accumulator and the judged count of the chain **now**: the judged count moves once a term, at the settlement; a proof made before and included after it is refused and made again.
- The tool refuses what a circuit would refuse, before it proves, with the reason: a key whose verdict is not out cannot exit, two unjudged keys cannot register, a seat under the floor cannot register, a value under the seat and the fee cannot bond, and so on (`wallet/prove_test.go`).

## Privacy: what the wallet does and does not hide

- It downloads **all** the leaves and **all** the records, and sends the node nothing which names its note, so the node learns that someone read the tree, not which note. The node still sees the network address of the wallet and the time: use a node you trust or a route which hides the address.
- The transaction is public: the relayer address, the nullifier, the new commitments, the amount of an unshield, its address and the proof. A deposit is public by design (who and when); the seat it makes is a note from then on. The privacy properties of the chain are in [ZBFT stage B](../zbft-stage-b.md), "What is hidden, and what is not".

## Limits

- The wallet reads `<circuit>.pk` with a check of its shape only (the number of wires and the domain: a key of another circuit is refused, because gnark would crash on it), not of its points. Take the proving keys from a directory on which `ceremony check` passed: it makes each proving key again from the transcript and compares it with the published `<circuit>.pk` and with the hash of the manifest.
- The wallet trusts the node it reads from for the state of the chain: it checks the data against each other (the root of the tree, the accumulator, the sealed root), but does not check a header, a signature of the committee or the consensus. A node which lies in a way that agrees with itself makes the wallet prove for a chain which is not the real one: the real chain refuses such a transaction. Read from a node you run or trust, and keep the note files until the transaction has landed.
- The wallet makes proofs; it does not sign or send a transaction, and does not watch for a transaction to land. Sending and the wait are the caller's.
- The proving of the register circuit (25,532 constraints) takes about 0.16 s on the host of the tests, 16 threads, with the key in memory; the key of the largest circuit is on disk the size the ceremony wrote (see the ceremony run). Reading the key and compiling the circuit take longer than the proof; `NewProver` does both once per command.
- Notes are plain files. A wallet which keeps many notes, encrypts them or recovers them from a seed is not built.
- The wallet reads the whole tree: at the limit of the tree (2^32 leaves) that is not a download any more, and a light way to read a path (an indexer which answers a path without learning the note) is not built.
