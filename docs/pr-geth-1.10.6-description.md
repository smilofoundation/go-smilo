**TLDR:** go-ethereum 1.10.6, the twenty-fifth step and a small one: 7 upstream commits, 3 fixes in our tree. A node with only the websocket server on now stops that server (`#23211`), a light node answers a pending-block request with its current header so `eth_sendTransaction` works on it (`#23215`), and the balance pre-check of a transaction counts the value it transfers (`#23244`, a consensus bug which hit Ropsten under EIP-1559). The fourth, putting back the decoding of legacy stored receipts (`#23247`), was taken in the pull request of 1.10.5. No consensus rule changes for any network of go-smilo (the pre-check refuses the same transactions as before and says so earlier), no database format change, no change of the config file.

## Behaviour which changes

- **Balance pre-check** (`97aacd9b3`): `buyGas` requires `gas * fee cap + value` of the sender's coin, not only `gas * fee cap`. go-smilo already takes the gas up front from the coin balance as well as from SmiloPay (`docs/fees.md`), so the sum is what the sender needs. A transaction whose balance covers the gas and the value one by one but not together was refused before too, one step later by the transfer (`insufficient funds for transfer`); now it is refused by the pre-check (`insufficient funds for gas * price + value: ... want <sum>`). **The same transactions are refused: no block is valid which was not, and none is invalid which was valid.** The error text differs.
- **Websocket stop** (`89fde59a8`): `httpServer.doStop` read the websocket handler from the HTTP handler, so with only `--ws` on the websocket `rpc.Server` was not stopped and its handler stayed set.
- **Light client** (`f05419f0f`): `HeaderByNumber(pending)` returns the current header, where it returned nothing and broke `eth_sendTransaction` on a light node. Not run on a light node here.
- `geth version` shows `1.10.6.0` and `GETH Version: 1.10.6-stable`.

## Security

- Advisories of go-ethereum, by range, with 1.10.6 inside it: CVE-2021-41173 (a crash through a `snap/1` request, fixed upstream in 1.10.9), CVE-2022-29177 (fixed in 1.10.17), CVE-2023-40591 (fixed in 1.12.1), and later p2p and RLPx advisories (CVE-2024-32972 and the ones of 2025 and 2026). **The sync ends at 1.10.16, so the last ones are not covered by it. Do not rely on the `snap` protocol with untrusted peers.**
- CVE-2021-39137 does not apply (our precompile copies its input).

## Not taken

- `cmd/evm/testdata/12` (go-smilo has no `cmd/evm/testdata`) and `eth/tracers/api_test.go` (go-smilo has no upstream tracer API).
- Upstream's version of `core/state_processor_test.go` (its error tests came back in 1.10.4, and this release changes one expectation in them): go-smilo keeps its own file, because upstream's cases carry Ethereum's account hashes. Its error cases are there, in `core/state_processor_london_test.go` and in the new test below.

## Tests

- New, each shown to fail without its fix:
  - `core/state_transition_errors_test.go` `TestBalanceCoversGasAndValueTogether`: a balance one short of gas plus value is refused by the pre-check (`want 26000000`); without the line it is refused later with `insufficient funds for transfer`. A balance of exactly the sum goes through.
  - `node/rpcstack_test.go` `TestStopClearsTheWebsocketHandler`: with only the websocket on, stopping clears its handler (fails with upstream's line of 1.10.5: `the websocket handler is still there after the stop`).
- Found by the unit run: `TestStateProcessorErrors` (ours) expected `insufficient funds for transfer` for a transaction which sends more than the balance; the pre-check now answers `insufficient funds for gas * price + value: ... have 0 want 1`. Upstream changed the same expectation in its test of this release. The case is refused either way.
- Upstream's `core/types/receipt_test.go` is the one of 1.10.5's pull request (legacy receipts).

## Also in this pull request

- `build/regression.mod` pins go-ethereum **1.10.6**: the pull request of 1.10.5 left it at 1.10.4 (the earlier steps moved it with the others).

## Checked

- Vet of all packages: no compile error.
- On the tree of the commit: the unit tests of all packages (104 packages ok; the run of the chain before had the one expectation above failing, fixed, and the whole set was run again), the byzantine validator tests, the end to end tests, the end to end networks with the even validators on the binary of this branch's parent (1.10.5, `geth-1105`) and the others on this branch, the live Tendermint networks of `consensus/test` in the CI groups `contract`, `base` and `topology`, `TestTendermintStartStopFPlusTwoNodes`, and all 42 Docker specs (16, 21 and 5): all exit 0. The chain ran on the tree before the change of the one expectation of `TestStateProcessorErrors`, a test file which no later step of the chain compiles.
- Not run: a light node's `eth_sendTransaction` (the change of `les`), a node with only `--ws` stopped by hand (the unit test above covers it).
