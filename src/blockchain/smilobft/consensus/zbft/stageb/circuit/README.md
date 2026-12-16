# Register circuit of ZBFT stage B (tool module)

**TLDR:** the gnark circuit of the registration of an anonymous seat ([docs/zbft-stage-b.md](../../../../../../../docs/zbft-stage-b.md)),
with its tests and the generator of the test fixtures of the node. It is its own Go module (`go-smilo-stageb-circuit`, Go 1.26.8,
gnark 0.16.5) because gnark needs a newer Go than the node; the node does not import it, it only reads `../testdata/*.json`.

- `circuit.go`: the constraints (`RegCircuit`), 25,534 of them.
- `witness.go`: honest and cheating witnesses (`opts`), the cases of `circuit_test.go` use them.
- `circuit_test.go`: 47 cases (15 accepted, 32 refused); a cheater builds the new note to match his lie, so the constraint of the rule is what refuses it. A proof binds each of the 11 public inputs.
- `mutants.sh`: takes out one constraint at a time (25 mutants; a mutant which does not compile is an error, not a kill) and checks that the cases fail; run in CI. Four mutants are KEPT: the non-zero test of the relayer hash (the hash itself binds the input) and three range checks (`q` 96 bits, balance 97 bits, balance 96 bits after the fee): no case needs them, the other checks (the 14 bit remainder, the final floor with its 96 bit check) already bound the values. They are belt and braces, not shown to be needed; removing them saves 487 constraints (25,534 to 25,047) and is a decision for the final circuit.
- `cmd/gen`: `go run ./cmd/gen ../testdata` writes `register.json` (a proof, its key from a single-party test setup, the public inputs
  with names) and `poseidon2_vectors.json`. The key is a test key and must never be used on a chain: the ceremony is another tool.

```
cd src/blockchain/smilobft/consensus/zbft/stageb/circuit
GOFLAGS=-mod=mod go test -count=1 ./...     # needs the module cache (network once)
make -C ../../../../../../.. zbft-stageb-fixtures
```

The node tests (`stageb`: `TestRegisterInputsOrder`, `TestPoseidon2Vectors`, `TestFixtureIsOfTheCircuitInTheTree`) fail when the fixture is
not made for `circuit.go` in the tree (the fixture carries its SHA-256), when the order of the public inputs differs, or when the hash differs.
