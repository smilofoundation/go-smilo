**TLDR:** go-ethereum 1.10.1, the twentieth step and a small one: EIP-2315 (the subroutine opcodes `BEGINSUB`, `JUMPSUB`, `RETURNSUB`) is taken out of the Berlin fork and removed from the EVM, and `core/forkid` and the Ethereum networks' Berlin block numbers come back upstream (go-smilo keeps Berlin **off** in every config of `params`). The rest is build and test data. No consensus rule changes for any network of go-smilo (Berlin is off, and the opcodes were never valid before it), no database format change, no config file change.

## Behaviour which changes

- **EIP-2315 is gone** (`7834e4a27`, `430f69e01`): the opcodes `0x5c`, `0x5d` and `0x5e` are invalid in the EVM again, also with `BerlinBlock` set (in 1.10.0 Berlin had them). `vm.Config.ExtraEips` no longer accepts 2315, the return stack is removed from the interpreter (`callCtx` has three fields again) and the structured logger no longer prints it. Nothing in a network of go-smilo changes: Berlin is off everywhere (`params/yolo_inactive_test.go` checks the chain configs), and before it the opcodes were never valid. go-smilo's own functions (`IsPrivate` as the last argument of every opcode function) keep it.
- Upstream also sets the Berlin block numbers of Ethereum's networks again (`9230ca492`, a revert of 1.10.0's unset). Not taken: go-smilo's configs have no Berlin number, which is what keeps the Berlin rules off.
- `geth version` shows `1.10.1.0` and `GETH Version: 1.10.1-stable`.

## Security

- Advisories of go-ethereum, by range, for 1.10.1: **CVE-2021-39137** (identity precompile overlap, `>= 1.10.0, < 1.10.8`) does not apply: our precompile returns a copy (test `TestIdentityPrecompileWithOverlappingOutput`, since the step of 1.10.0; the copy is in go-smilo since v1.9.7.3). **CVE-2021-41173** (a crash through a `snap/1` request, `< 1.10.9`), **CVE-2022-29177** (`< 1.10.17`) and **CVE-2023-40591** (`>= 1.10.0, < 1.12.1`) are inside their ranges, and the later steps of this sync bring the fixes of the first two (1.10.9, 1.10.17 is after the 1.10.16 where this sync ends).
- **Later advisories reach past where this sync ends:** `CVE-2024-32972` (`< 1.13.15`) and the p2p advisories of 2025 and 2026 (`<= 1.16.x`) are about p2p messages and RLPx and have our version in their range, and this sync stops at 1.10.16. They are not part of this step and are not fixed by it.

## From go-ethereum

- `tests/testdata` (submodule) moves to the reference tests without the EIP-2315 tests, `build/ci.go` (Ubuntu Hirsute and the PPA build) is not taken, `params/version.go` is 1.10.1.
- The vendored go-ethereum is v1.10.1 (15 files: `core/vm`, `params`). `go.mod` and `go.sum` change only the go-ethereum line, and `build/regression.mod` follows.

## Note on the commit message

- The message of the commit says the snap test also allows 250 requests. That limit is from the step of 1.10.0 (already merged); this commit only changes how the test closes its cancel channel.

## Not taken

- The build files (`build/ci.go`) and the reference test data submodule pointer.

## Tests

- `core/vm/runtime/eip2315_test.go` `TestSubroutineOpcodesAreNotInBerlin`: each of the three opcodes is an invalid opcode with Berlin off and on. It **fails on the tree of 1.10.0** (`invalid subroutine entry`, `invalid retsub`, `invalid jump destination`) and passes here.
- Upstream's tests of 1.10.1 are in: `core/vm` (the instruction tests without the return stack, with go-smilo's arguments), `core/vm/runtime`, `core/forkid` (go-smilo's chain configs, so the Berlin numbers of the upstream test are not taken), the tracers.
- Two of our test files follow the new `callCtx`: `core/vm/mulmod_test.go` and `core/vm/private_state_test.go`.

## Checked

- Vet of all packages (no compile error). Unit tests of all packages needed three runs, and each of the first two failed in a test of upstream's, in a package this change does not touch: `TestMessageSeal` of `whisper/whisperv6` (`pow too small 35.31`, a random seed, while the chain tests ran; 15 of 15 alone), and `TestSyncBloatedProof` of `eth/protocols/snap` (`panic: close of closed channel`: the peers of a test share one cancel channel and each failed delivery closes it, so a second failure panics; seen once, not reproduced in 2100 more runs alone and under load). Our copy of the snap test closes the channel through one guarded helper (`closeCancel`, four places). The third run, on the final tree, is told at the end.
- The third run of the unit tests, on the final tree: 100 packages ok. The chain tests below ran on the tree before the change of the snap test file (a test file of a package which none of them import).
- The byzantine validator tests, the end to end tests and the end to end networks with the even validators on the binary of the 1.10.0 merge commit (`af56d5011`) and the others on this branch (private and failing transactions included): exit 0.
- The live Tendermint networks of `consensus/test`, in the CI groups `contract`, `base` and `topology`, and `TestTendermintStartStopFPlusTwoNodes`: all pass (these are the groups which found the fault of 1.10.0, so they are run before the push now).
- All 42 Docker specs (16, 21 and 5), on the regression repository's `master` (it has the genesis fix of 1.10.0).
- Binaries of the 1.10.0 merge commit and of this branch: config files load both ways (no new key), one `--dev` data directory old, new, old, new keeps its balances and shows no upgrade line, `typeof shh` is `object`, `geth db inspect` runs.
- Not run: EIP-2315 on a network (the opcodes are gone, so there is nothing to run), the tracers of `eth/tracers` against a contract which uses a return stack (upstream removed that too).
