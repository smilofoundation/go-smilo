# Circuits of ZBFT stage B (tool module)

**TLDR:** the five gnark circuits of stage B ([docs/zbft-stage-b.md](../../../../../../../docs/zbft-stage-b.md)): register, deposit, exit,
bond and unshield, with their tests, the mutation tool and the generator of the test fixtures of the node. It is its own Go module
(`go-smilo-stageb-circuit`, Go 1.26.8, gnark 0.16.5) because gnark needs a newer Go than the node; the node does not import it, it only
reads `../testdata/*.json` (and, in a test, the source files of the circuits, to check the pin).

- `core.go`: what register and exit share: the hash helpers, the comparison, the Merkle path, the domain tags and the judging of the two key slots of a note (the accumulator and the verdict leaf, the rate, the penalty by a division hint, the slot order). A change here changes both circuits, so both are tested and pinned.
- `register.go` (25,532 constraints), `exit.go` (24,195), `bond.go` (10,890), `unshield.go` (9,173), `deposit.go` (1,789): one circuit each, measured by `TestRegisterConstraintCount`.
- `witness.go`, `witness_more.go`: honest and cheating witnesses. A cheater builds the new notes and the hashes to match his lie, so the rule under test is what refuses it, not a mismatch of a hash.
- `circuit_test.go`, `others_test.go`: 138 cases (register 49, deposit 12, exit 38, bond 22, unshield 17), and a test that each public input of each circuit is bound by its proof.
- `spec.go`: the five circuits as data (`Specs`): the default witness, the files of each; `Pin` is the SHA-256 of those files, which the fixture carries.
- `mutants.py` (run by `mutants.sh`, in CI): takes out one constraint at a time (every `AssertIsEqual` and every `ToBinary` which is a check) and a list of hand-written mutants, each on a copy of the module, and runs the cases of the circuit it belongs to (register and exit for `core.go`). A mutant which does not build is an error, not a kill. 89 mutants: 81 killed, 8 kept; seven are in `KEPT` and one is hand-written (`exit: the judged flag ignores the judged count`), each with its reason in the script (a check which another check already implies). The booleanity of a path index is enforced by gnark's `Select` and has no mutant. A kept mutant which a case starts to kill is an error too, so the list cannot go stale.
- `cmd/gen`: `go run ./cmd/gen ../testdata` writes `register.json`, `deposit.json`, `exit.json`, `bond.json`, `unshield.json` (a proof, its key from a single-party test setup, the public inputs with names and order, the pin) and `poseidon2_vectors.json`. The key is a test key and must never be used on a chain: the ceremony is another tool (`ceremony/`).

- `ceremony/` and `cmd/ceremony`: the multi party setup of the keys (phase 1 once, phase 2 for each circuit, two beacons, a manifest and a check which runs the whole ceremony again, the keys in the blob of the genesis); the runbook is [the ceremony](../../../../../../../docs/runbooks/zbft-stageb-ceremony.md). `go test` runs a ceremony of three parties at 2^11; `ZBFT_CEREMONY_FULL=1 go test -run TestFullCeremony ./ceremony` runs the five circuits at 2^15 (about an hour on a loaded host).
- `wallet/` and `cmd/stagebwallet`: the holder's side: notes, the note tree and the verdict lists rebuilt from the chain's public data, the five provers, the RPC client; the runbook is [the wallet](../../../../../../../docs/runbooks/zbft-stageb-wallet.md). `wallet/vectors` and `cmd/walletvectors` make the scenario which the node replays through its ledger (`../testdata/wallet_scenario.json`, with the test term key `../testdata/wallet_key.json`: its secrets are public, a test key).
- `cmd/devkeys` (`ceremony.WriteDevKeys`): the keys of the five circuits from ONE party for a test chain (`<circuit>.pk`, `.vk`, `.nodevk`, `genesis-keys.json`); whoever runs it can forge a proof, `ceremony check` refuses its files. The live test of the node uses it.
- `hashexport.go`: `Hash` and `Compress`, the hash of the circuits, for the wallet.

```
cd src/blockchain/smilobft/consensus/zbft/stageb/circuit
GOFLAGS=-mod=mod go test -count=1 ./...     # needs the module cache (network once)
GOFLAGS=-mod=mod sh mutants.sh              # needs python3
make -C ../../../../../../.. zbft-stageb-fixtures
```

The node tests (`stageb`: `TestFixturesAreOfTheCircuitsInTheTree`, `TestInputsOfEveryCircuitFollowTheCircuit`, `TestAProofVerifiesUnderItsOwnKeyOnly`,
`TestPoseidon2Vectors`, `TestTagsAreTheSameInTheCircuitsAndTheNode`) fail when a fixture is not made for the files of its circuit in the tree,
when the order of the public inputs differs, when a proof verifies under a key which is not its own, or when a tag or a hash differs.
