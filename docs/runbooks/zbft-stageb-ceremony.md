# ZBFT stage B: the setup ceremony of the five circuits

**TLDR:** a Groth16 key made by one party lets that party forge any proof, that is mint notes and keys, so a chain needs keys from a ceremony in which at least one party kept its secret and destroyed it. `stageb/circuit/ceremony` (library) and `cmd/ceremony` (command) run it: one shared phase 1 (powers of tau, size 2^15) and one phase 2 for each of the five circuits, then a seal with two public beacons, a manifest which anyone can check by running the whole ceremony again from the transcript, and the keys in the blob the genesis holds. The tool is built and tested (a ceremony of three parties at 2^11 in the tests, the five circuits at 2^15 in a full run, see "What was run"); **no ceremony for a real chain has been run**: it needs real parties, which is not something a program can do.

## What it is, in one picture

```
phase 1 (shared, circuit independent)       size 2^15 = 32768 >= 25,532 constraints of register (the largest)
  p1-000 (empty) -> p1-001 (party 1) -> p1-002 (party 2) -> ... -> p1-00N
  seal with beacon B1  ->  commons.bin + phase1.json

phase 2 (one chain for each circuit: register, deposit, exit, bond, unshield)
  start (from commons and the R1CS compiled from the sources)
  -> contribution 1 -> contribution 2 -> ... -> contribution M
  seal with beacon B2  ->  <circuit>.pk (proving key), <circuit>.nodevk (the blob of the genesis)

manifest.json: the hash of every file, of the R1CS of each circuit, the pin of the sources, the keys
check:         runs the ceremony again from the files, compares everything, compares the keys with a genesis
```

## Who does what, and the order

- **The coordinator** (anyone: the tool trusts nobody) publishes the sources (the commit of the circuits), the list of the parties in order, the date and the rounds of the public randomness which will be the two beacons, **before the first contribution**.
- **Each party** receives the file of the party before, checks it (`-prev` gives the file before that, so the last step is verified first, in phase 1 and in phase 2), contributes, publishes the SHA-256 of the file it made, and **destroys its machine's copy of its secret** (the tool never writes the secret to a file: the library draws it from the system randomness inside the call and the call returns only the new file). A party which can run on a machine of its own, off the network and from a fresh boot, should.
- **Phase 1 first, then phase 2.** The five phase 2 chains can run in parallel, each with its own parties, but each party of phase 2 should be the same people as phase 1 only if they are willing to be: the security is "one honest party in phase 1" and "one honest party in the phase 2 of each circuit". A circuit with one honest party less than the others is the weak one: the five need the same care.
- **The seal** is a pure function of the files and the two beacons: anyone can run it again and must get the same keys. The beacons are chosen **before** the last contribution is known to anyone but its party, from public randomness nobody could choose (for example the output of a drand round of a time announced in advance), and they must be different (`ErrSameBeacon`) and at least 32 bytes (`ErrBeacon`). The tool cannot check where a beacon came from: the coordinator publishes the round and everyone checks it.

## Commands

All run in the directory of the circuits (the module `go-smilo-stageb-circuit`, Go 1.26.8): the keys carry the hash of their sources.

```
cd src/blockchain/smilobft/consensus/zbft/stageb/circuit
export GOFLAGS=-mod=mod
go build -o ceremony ./cmd/ceremony

# phase 1
./ceremony phase1-init       -out p1-000.bin
./ceremony phase1-contribute -in p1-000.bin -out p1-001.bin                  # party 1
./ceremony phase1-contribute -in p1-001.bin -prev p1-000.bin -out p1-002.bin # party 2 verifies the step before first
./ceremony phase1-seal       -files p1-001.bin,p1-002.bin -beacon HEX_B1 -dir DIR   # writes commons.bin and phase1.json

# phase 2, for each circuit NAME in register deposit exit bond unshield
./ceremony phase2-init       -circuit NAME -commons commons.bin -out NAME-000.bin
./ceremony phase2-contribute -circuit NAME -commons commons.bin -in NAME-000.bin -out NAME-001.bin
./ceremony phase2-contribute -circuit NAME -commons commons.bin -in NAME-001.bin -prev NAME-000.bin -out NAME-002.bin   # verifies the step before first
./ceremony phase2-finish     -circuit NAME -commons commons.bin -phase1 phase1.json -files NAME-001.bin,NAME-002.bin -beacon HEX_B2 -dir DIR

# the record, and the check by a third party who has the files and the sources
./ceremony manifest     -dir DIR -out manifest.json
./ceremony check        -manifest manifest.json -dir DIR [-genesis genesis.json] [-min-parties 2] [-expect-hash HASH_OF_MY_FILE,...]
./ceremony genesis-keys -manifest manifest.json -dir DIR > keys.json        # the five blobs, to put under config.zbft.stage-b.keys
```

- Every command prints the SHA-256 of the files it reads and writes. A party publishes the hash of its file; the next party and the checker compare.
- A file which exists is never overwritten (`O_EXCL`: contributions, `phase1.json`, `<circuit>.json`, `.pk`, `.nodevk`, the manifest): a contribution is not redone by mistake over the only copy of a step. Outputs go to a directory which does not hold an earlier run.
- `-n` is the domain size (default 32768 = 2^15). The register circuit has 25,532 constraints (public inputs are not counted), so 2^15 is the least power of two which holds it and the same phase 1 serves the other four. `check` refuses a manifest with a smaller domain unless `-allow-small` (a test ceremony).
- `check -genesis FILE` compares the five keys of the manifest with the ones in a genesis file: `config.zbft.stage-b.keys` by circuit name (register, deposit, exit, bond, unshield). A key of another circuit, or swapped (exit for unshield), is refused.

## What the tool checks, and what it cannot

- **Chain integrity:** each step verifies against the step before, from the empty start which the tool makes itself (the start is never read from a file). The R1CS is compiled from the sources, never read from a file: its SHA-256 is in the manifest and the same in another process.
- **`check` makes everything again and compares it with the manifest:** the hash of every file of the transcript, the commons (made from the chain, and the published `commons.bin` if it is in the directory), the proving key of each circuit (made from the chain, and the published `<circuit>.pk` if it is in the directory: the file the wallet reads is the one the chain makes), the node key and its hash, the number of constraints, the pin of the sources, the order of the five circuits and the two beacons. `-min-parties` (default 2) refuses a phase with fewer contributions than that, and the command prints how many there are in each phase: a ceremony of one party is a setup by one person who knows the secret.
- **Each party finds its own file in the chain.** The tool cannot know who contributed: a coordinator who also runs the last parties could drop an honest party and have the later parties contribute on its predecessor, and the shorter chain verifies. So every party runs `check -expect-hash HASH_OF_THE_FILE_IT_MADE` (the hash it published): the check fails unless that file is in the transcript. A party which does not check protects only the others.
- **Hostile files:** the file is a regular file of the size this circuit's files have, and the number inside it is the domain size, **before** the library allocates anything (a file of another size, a device, a sparse file of 50 GiB, another N: refused without a read; `TestPhase2ListLengthsAreCheckedBeforeTheyAllocate`). A phase 2 file also states the length of three lists of points, which the library allocates before it reads the points: the tool reads those lengths from the file first and refuses any which is not the circuit's (without this a file of the right size with one length of four billion made the library ask for 256 GB and die with a fatal out of memory, which no `recover` catches). The layout is that of gnark 0.16.5 (the pinned version): a gnark which adds a length to the format needs the check changed, and the tests of the phase 2 files fail on it.
- **Contribution randomness:** the library draws the secret of a contribution from `crypto/rand` only: a party cannot add its own entropy through the tool (`Contribute()` takes none). A party who does not trust its system randomness runs on a machine it does.
- **What it cannot see:** whether a party really destroyed its secret, whether a beacon came from where the coordinator says, and whether the people are independent. That is the ceremony, and not a program.
- **Not built:** an import of the Perpetual Powers of Tau (a phase 1 which others ran for years). It is a different trust choice (a file of 2^28 points, converted to this tool's phase 1 format) which this tool does not make; the phase 1 here is run by the parties of the chain.

## What was run

- **Tests (CI):** a ceremony of three parties in each phase, at 2^11, on the deposit circuit (1,789 constraints): the keys prove and verify, the seal is reproducible, the keys are the node's blob and verify in the node's own verifier (`stageb` `TestCeremonySealedKeyVerifiesInTheNodeVerifier`: the file `testdata/ceremony_mini_deposit.json`), and not under the single party key; every refusal above is a test. The command line runs a one circuit ceremony at 2^11 (`cmd/ceremony` test).
- **A full ceremony at the real size** (five circuits, 2^15 = 32768, three parties in phase 1, two in each phase 2, the beacons `11…11` and `22…22` of 32 bytes, made for the run: not public randomness), through the command line, then `manifest`, `check` and `genesis-keys`, on one host (16 threads, shared with other jobs): phase 1 (three contributions and the seal) about 4 minutes, a phase 2 (start, two contributions, the seal) 4 to 6 minutes for each circuit, `manifest` seconds, `check` (the whole ceremony again, with `-min-parties 2` and `-expect-hash` of one phase 1 and one phase 2 file) **6 minutes 29 seconds, 170 MB of memory**, ended "the ceremony verifies"; `genesis-keys` wrote the five blobs. Sizes: a phase 1 file 6,291,721 bytes, `commons.bin` 6,291,400; the proving keys register 4,942,099, deposit 1,320,953, exit 4,736,975, bond 2,706,037, unshield 2,447,819 bytes; the node keys (the blob of the genesis, in bytes) register 1,216, deposit 768, exit 1,024, bond 1,088, unshield 1,024. The logs of the run are in the maintainer's notes (`docs/local/logs`, not in the repository); the run is reproduced by the commands above and the script of the tests (`ZBFT_CEREMONY_FULL=1 go test -run TestFullCeremony ./ceremony`).

## After the ceremony

- Put the five blobs from `genesis-keys` under `config.zbft.stage-b.keys` of the genesis (names: register, deposit, exit, bond, unshield), and run `check -genesis` on the final file. The node refuses a genesis whose keys do not parse, are not distinct or do not have the number of public inputs of their circuit.
- Publish the transcript (every file of every party), the manifest, the sources' commit, the two beacons with their sources and the hashes each party published. A key without its transcript is a single party key as far as anyone can tell.
- The proving keys (`NAME.pk`) go to the wallets: the wallet runbook ([ZBFT stage B: the wallet](zbft-stageb-wallet.md)).

## Not a ceremony: the test keys

`go run ./cmd/devkeys DIR` (circuit module) makes the keys of the five circuits from ONE party for a test chain (the live tests of stage B, [the wallet](zbft-stageb-wallet.md)). The secret of its setup is drawn in the process, so it can forge a proof; its files have no transcript and `ceremony check` refuses them. A chain which holds value takes the keys of a real ceremony.
