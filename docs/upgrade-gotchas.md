# Upgrade gotchas

**TLDR:** what went wrong, or nearly did, while porting Autonity 0.6.0 to 0.7.1 and releasing it. Read it before porting Autonity or syncing go-ethereum, and add to it afterwards.

The steps are in the runbooks: [port an Autonity release](runbooks/autonity-release.md) and [sync with go-ethereum](runbooks/geth-sync.md).

## Knowing what upstream is

**TLDR:** check with git, not from memory or from version files.

- An Autonity release says nothing about its go-ethereum base. Ask git which geth tags it contains. 0.6.0 is on 1.9.15, not on 1.9.13 as we first wrote.
- An Autonity clone also carries go-ethereum's tags. `v1.0.0` and `v1.1.0` are go-ethereum from 2015, `v1.1.1` is Autonity from 2025.
- `v0.13.0` and `v1.1.1` do not descend from the Autonity release before them. A list of commits between the tags is not the whole change there.
- Our node code and our vendored go-ethereum packages are on different versions: see `vendor/modules.txt`. A go-ethereum fix can belong to either.
- `Liquid.sol` of 0.10.1 is marked `UNLICENSED`. Check licences of new files before taking them.

## Porting upstream code

**TLDR:** upstream has bugs too, and it does not know what go-smilo added.

- Upstream stops the node with a panic where a log line is right: a contract upgrade can change what the contract returns.
- Upstream 0.7.0 recorded no economic metrics at all.
- Our own genesis test passed even when `geth init` failed: it checked a nonce which the default chain has too.
- Upstream removes things we keep, such as `geth init`.
- Before fixing code which came from upstream, read its later history. Autonity rebuilt the unmined block handling in 2022 (commit 84f1590f7, a liveness fix), the code we found a deadlock in.
- Upstream has no SmiloPay and no private transactions. Check every change to gas, fees or state processing against [Fees and SmiloPay](fees.md).
- A private transaction with a gas price splits the chain: only its parties run it, so balances differ.
- A contract change can make old chains impossible to upgrade, as from 0.6.0 to 0.7.0. Say so in the release notes.

## Merging go-ethereum

**TLDR:** resolve against what upstream's own commits changed, not by side.

- go-smilo is ahead of its go-ethereum base in some places (`accounts/abi`, enode URLs) and a generation behind in others (`miner`, `les`). Upstream's work on those does not apply.
- A call which disappears in a conflict may have moved. In 1.9.8 the peer metrics call went further down `p2p/server.go`.
- Taking upstream's side of an import conflict can import a package twice.
- `cmn/` is not a copy of upstream's `common/`.
- `params/version.go` has the go-ethereum version twice. `geth version` prints `SmiloVersion*`, not `Version*`.
- Upstream renames reach code only we have: `rpc.NewJSONCodec` was also used by our rate limited client.
- go-smilo may have taken a change already. 1.9.9's Muir Glacier delay was here, and half of its `PostChainEvents` removal. Check before merging, and after: count the event sends before and after.
- `params/config.go` has `ChainConfig` literals without field names. A new fork field needs a value at the right position in each.
- go-smilo may have its own version of what upstream adds. Quorum had six `SimulatedBackend` methods before go-ethereum did, and the merge kept both copies.
- When upstream changes how an event travels (1.9.10: pending logs from the bus to a feed), check the sender and the receivers. Merged receivers waiting on a feed our miner never fills fail silently.
- An upstream test can assume a fixed limit which a go-smilo chain sets itself, such as the transaction size.
- The Docker specs build against go-smilo's Go code. A rename there (1.9.14: `utils.RPCPortFlag` to `HTTPPortFlag`) stops them compiling: it needs a branch of the same name in the regression repository.
- A release can add an Ethereum test network along with the code it tests (1.9.15: YoloV1). Take the code, inactive without its fork block, and leave out the flag, genesis and bootnodes. The new fork field still needs its place in every unnamed `ChainConfig` literal.
- A callback replaced by a stand-in during a port stays unnoticed: the header chain was given `func() bool { return false }` for its interrupt since the Autonity 0.6.0 port, while Autonity passes the real one.
- A tool upstream adds may need a large dependency, as the Route53 deployer needs the AWS SDK. Leaving it out means removing its command too.
- A comment saying why we do something upstream doesn't is a warning. Resolving 1.9.10 we dropped a line whose comment said it kept the new block's difficulty cached, and the start-stop tests then crashed on a stopped node.
- A fixed struct tag renames a config key. `ExternalSigner` had the tag `toml:"omitempty"`, so every config file of earlier releases has the key `omitempty`, and 1.9.15's fix stopped the node on it. `cmd/geth/testdata/config-v*.toml` are files of earlier releases which have to load.
- Removing a service removes its config section. `dumpconfig` had written it into config files, and the node then refuses to start. 1.9.8 did this with the dashboard.
- A patch release can contain a regression. 1.9.8 compares header hashes in the freezer, and that broke the rebuild of indexes from it, which 1.9.9 fixed.
- A pull request text is a claim too: we first wrote that this hash check had been here already. It had not, and that hid the regression.
- An upstream test may not fit as it is: the new Parity test compares bytes, and ours has to change the gas limit of the expected file first.
- The command wrapper on our machine condenses `git diff`: filtering its output for `+` and `-` lines can show no change where there is one.
- A new `eth` protocol version has to reach every engine's message table (`consensus/protocol.go`). The node panics while starting if one is missing.
- A rewritten component can drop behaviour of ours without a conflict in the lines which matter. 1.9.11's dialer counts static dials against the peer limit: a permissioned node, which has no dynamic slots, would have dialed nobody.
- Where our file differs from upstream in a few lines, take upstream's new file and apply them again. It is safer than resolving its hunks one by one.
- A shortcut upstream adds can rest on a line we left out. 1.9.11 no longer hashes the storage of an unchanged account, and ours kept a zero storage root for new accounts: a different state root, and a panic.
- A line commented out with a `FIXME` has a reason, find it before going on. Ours was that `emptyRoot` of `core/state` was the hash of empty bytes, not the root of an empty trie.
- When upstream adds another way of storing accounts, it will not have SmiloPay. 1.9.13's snapshot held nonce, balance, root and code only. Search for every place which encodes or decodes an account: `core/state/snapshot` has four.
- A feature which is off for the node can be on elsewhere: `core.NewBlockChain` with no cache config turns snapshots on, which the unit tests use.
- A fix from the next release may patch code which only that release has. Read the conflict before resolving it: three of nine snapshot fixes did not apply to 1.9.13.
- go-smilo's names can mean something else than upstream's: `--testnet` is Smilo's network. Upstream renaming it to Ropsten is not ours to follow.
- A new default can point at Ethereum. 1.9.11 turns on DNS discovery of Ethereum's nodes: our list of trees is empty on purpose.
- Our copy of a Quorum function may differ from Quorum's. A commit to fix lint turned the permission check around. Where code looks odd, compare it with where it came from.
- When upstream renames a file we changed, check that our change arrived in the new one.
- A change go-smilo already ported can be applied a second time without a conflict. 1.9.14 locked `importMu` twice in `ImportECDSA`, and the test hung until its timeout. Compare added lines with their neighbours.
- A shortcut upstream adds around funds does not know SmiloPay. 1.9.14 caps an estimate by the balance and then treats "insufficient funds" as final: it is capped by SmiloPay too.
- Where two states are involved, check every place which makes an EVM, not only block processing. `GetEVM` chose a private state and passed another one, and the tracer's replays had none chosen: value to a new account failed from `v1.9.7.0` to `v1.9.13.0`. Block processing was right, so no chain test saw it.
- Both sides can add a parameter of the same type. `MakeChain` had our `useExist bool` and upstream's `readOnly bool`: it needs both, in every caller.
- Code upstream commented out of an earlier port can be the code a later release brings: the transaction indexer was here since Autonity 0.6.0. Check what it was waiting for.
- A new check at start-up can reject our own presets. `v1.9.7.0` brought go-ethereum's check of the fork order, and `--sport` and `--testnet` did not start until after `v1.9.13.0`. No test started them. Tests now start both and run a network with their rules.
- `--rinkeby` and `--goerli` don't build Ethereum's genesis blocks, since at least `v1.9.2.5`: our accounts have SmiloPay. `params.RinkebyGenesisHash` and `GoerliGenesisHash` are not ours.
- A rewrite brings bugs which upstream fixes many releases later. 1.9.11's `goja` console crashed on `admin.sleep()`; the fixes came from 1.9.14 to 1.9.23, and one case never was. Its new send loops could block the node, fixed in 1.9.16.
- A rewrite of the `node` package removes `ServiceContext`, `Register` and `Service`: everything a node runs is a `Lifecycle` registered on it (`RegisterLifecycle`, `RegisterAPIs`, `RegisterProtocols`), and a service gets what it needs from the node it is given (`stack.EventMux()`, `stack.Server()`, `stack.OpenDatabase`). 1.9.19 hit `eth`, `les`, whisper, ethstats, graphql and our plugin manager, permission control and engines. Write the new `node/node.go` from upstream's file and add ours (plugin manager, the event mux of go-smilo, the permission flag on the p2p server, the in-process ready event, `IsPermissionEnabled`, `GetNodeKey`), as 15 conflicts resolved one by one would lose lines. `node/smilo_test.go` covers them.
- A node which stopped can not start again: it is closed, and its data directory lock and databases with it. Tests which stop and start a validator make the node again on the same data (`makePeer` and `makeValidator` return how to do it).
- `node.Config` lost `GraphQLHost` and `GraphQLPort`, as GraphQL moved to the HTTP-RPC server, and every config file written by an earlier release has them: the node stopped on `field 'GraphQLPort' is not defined`. They stay as keys which nothing reads. `cmd/geth/testdata/config-v*.toml` found it, which is what they are for.
- `Post` on an event mux waits for the subscribers: a test which subscribes and starts the node before it reads the event hangs. The permission control reads it in a goroutine of its own.
- A service registered on a node before another one can ask for it only if the node says so: the plugin manager goes first, and the permission control gets the full node it needs as an argument, since `stack.Service(&x)` is gone. `stack.Lifecycle(&x)` finds a registered one by type.
- An interface which upstream splits can be left whole where our code needs the whole: the engines of go-smilo read the state of the chain in their header checks, so they take `consensus.ChainHeaderReader` in the methods of the interface and `consensus.ToChainReader` gives them the full chain, which every caller of ours is.
- Every release moves the trusted checkpoints of Ethereum's light client networks. They are not ours: keep our side of the four conflicts in `params/config.go`, and don't count them as work taken.
- A flag can be ignored by us for years: `--dev` took neither `--password` nor `--miner.etherbase` until go-ethereum 1.9.18, and stopped with "could not decrypt key with given password" for any keystore account. Test a flag with the data it needs: `TestDevModeWithExistingAccount` makes the account first.
- A refactor of how the EVM makes its calls lands between our private state code. 1.9.17 stopped building a contract for a precompile or for an account with no code, in all four call functions, and moved the precompile lookup into the callers. Take upstream's structure and put the choice of the state and the transfer rules of Quorum back around it (12 conflicts in `core/vm/evm.go`, written again from the last clean version by script). `core/vm/call_variants_test.go` runs the four calls on code of the private state, a revert, an invalid opcode, a precompile and an empty account: **run such a test on the release before as well** and compare, which proved the rewrite kept the results and the gas.
- A commit of the light client spreads: 1.9.17's pruning of light chain data changed `core/rawdb`, `core/chain_indexer.go`, the downloader's fork ancestry limit, `trie`'s `Commit` (a callback), `GetTd` (a context) and added `--light.nopruning`. `les` and `light` stay as they are, so the commit's parts outside them are taken only where something else needs them (the `Commit` and `GetTd` signatures), and the flag which would do nothing is left out. Check each file the commit touches for who calls it.
- Fixes taken from a later release come back when that release is merged: the replay of 1.9.17 met `4edbc1f2b` and `43e2e58cb`, taken in the 1.9.16 step, and conflicted with them. Take our side.
- Our name for something upstream renames goes on: `params.GetImmutabilityThreshold()` carries Quorum's own limit, and the downloader sets its package variable at start. Upstream split the constant in two (full and light), and the variable it is set into had to follow.
- A release can bring in a vulnerability which the next one fixes, and an advisory says so only in its vulnerable range. go-ethereum 1.9.16 brought the `uint256` library at version 1.1.0, in which `mulmod(a, b, 0)` panics: a transaction stops every node which processes it (CVE-2020-26242, fixed in 1.9.18 by `uint256` v1.1.1). We pinned v1.1.1, and `core/vm/mulmod_test.go` panics on 1.1.0. Read the list of advisories by range before a step, and the commits of the next two releases after it.
- A rewrite of the EVM lands on every opcode, and our additions sit inside them. 1.9.16 moved the stack to `uint256`: 51 conflicts in `core/vm/instructions.go`, 36 of them only our extra `IsPrivate` parameter and the rest the choice of the public or private state in `BALANCE`, `EXTCODESIZE`, `EXTCODECOPY`, `SLOAD`, `SSTORE` and `SELFDESTRUCT`, the `IsPrivate` of calls and creates, and the error of a bad jump. Sort the conflicts by whether our side differs from the base apart from the signature, take upstream's text for the first kind and write the rest again on the new types. `core/vm/private_state_test.go` fails when one opcode reads the public state.
- `NewEVM` pushes the private state as the state to work on, so a test of the private choice has to push the public one first: that is where a private contract is reached by public code, such as a delegated call to a library.
- A release can need a newer vendored module than the one we have. 1.9.16's `trie` uses `crypto.KeccakState`, which the vendored 1.9.15 lacks, and `core/vm` needs `uint256`. `GOFLAGS=-mod=mod go get <module>@<version>`, then `.github/scripts/vendor-sync.py` for the files. `go mod vendor` demands `go mod tidy` first, and that moves the language version to 1.23 and changes about a hundred lines of `go.mod`: not that.
- An upstream test can lack what a chain of ours needs: the new gas price oracle test sends transactions with a gas price, and gas takes SmiloPay, which grows with the balance. A balance of 1e6 coins covers its 32 blocks.
- A new upstream test can cover code we leave out. The priority client test of the light server (`les`) failed here, and was removed with its test data.
- The tool `evm t8n` is not taken: its expected state roots are those of Ethereum, and ours differ with SmiloPay in every account.
- A new default of upstream's is not ours by default: 1.9.16 caps `eth_call` and estimates at 25 million gas. The gas limit of our blocks is set at 190 to 230 million, so the cap stays off by default, and the fee cap of a transaction sent through the node (1 coin) is on.
- A helper can start returning the scheme. 1.9.19's `Node.HTTPEndpoint()` and `WSEndpoint()` include `http://` and `ws://`, two callers of ours added their own, and `TestDynamicRpcs` posted to `http://http//127.0.0.1:port`. Only the CI group which runs that test failed: search for `"http://" +` and `"ws://" +` after a change of this kind.
- A test which makes a node with the default config takes the default port and data directory, and fails when packages run at the same time (`address already in use`). The two whisper tests did, after 1.9.19: give such a node a port and directory of its own.
- A signature which gains an argument reaches every caller of ours, tests included. 1.9.20's `types.NewBlock` and `types.DeriveSha` take a hasher: `new(trie.Trie)` gives the roots they gave before. `go vet ./...` shows the first error of each test package only, so script the change instead of fixing it package by package.
- The database format can change in a patch release. 1.9.20 stores contract code under `c` and the hash. `rawdb.ReadCode` tries the old key first, so databases of earlier releases read. The database version goes from 7 to 8 at the first start, and the older binary then refuses to start (`database version is v8, ... only supports v7`): a clean stop, not silent loss, but there is no way back without a copy of the data. Search for code which reads or writes by the raw hash: none of ours did, and `core/state/code_prefix_test.go` holds both layouts.
- Upstream can delete a method which a package of ours still needs. 1.9.20 removed `BlockChain.Rollback` (the downloader rewinds with `SetHead` now) and kept it on the light chain, so our `les` split its interface in two: the shared one has `SetHead`, the fetcher's has `Rollback`.
- We can hold a different lock than upstream, and the merge keeps ours unnoticed. Our `SetHead` took `bc.mu` where go-ethereum's takes `chainmu`, since 1.9.8. It takes both now, `chainmu` first as the insert path does.
- An old workaround may be what upstream replaces. The re-enabling of fast sync after a rewind in `eth/sync.go` is from the first commit of go-smilo, and 1.9.20 replaced it with the pivot it records (`rawdb.ReadLastPivotNumber`). Take upstream's, and check the lost lines.
- Our freezer stops with `close(quit)` and a wait, where upstream's `Close` sends on the channel and blocks while the loop writes a batch. Re-apply that when upstream's file is taken whole: the threshold is set when the freezer is made (`params.GetImmutabilityThreshold()`), which is after the flags are read.
- When upstream deletes a component we keep, merge a version of upstream without the deletion. A deletion hunk which does not conflict still applies: 1.9.21 removed whisper, and the first replay took whisper out of `cmd/utils`, `cmd/geth` and `mobile` without one conflict, so the build broke far from where the cause was. Make a ref from the release with the removing commits reverted (`git worktree add <dir> v1.9.21`, `git revert --no-commit <commits>`, commit, `git tag v1.9.21-<name>` in the clone) and replay that: the conflicts left are the real ones.
- `accounts/abi` being ahead of upstream does not mean it has upstream's fixes. 1.9.21's `getTypeSize` fix was missing here, and an array of static tuples had the wrong size (64 for `tuple[2]` of two words, 128 right). Read every upstream commit which touches `accounts` after each step, even where we keep our side.
- `go list -m all` (and any `-mod=mod` command) can rewrite `go.mod`: it moved `golang.org/x/time` and a `protobuf` version, and the vendor check then refused to build. Rebuild `go.mod` from `HEAD` with only the intended version lines, and look at `git diff go.mod` with `rtk proxy`.
- A release can bump what the module needs, and the vendored copies follow: 1.9.21 moved `goja`, `goleveldb`, `x/net`, `x/text` and `x/sys`. The new `x/sys` needed a package the old list lacked (`internal/unsafeheader`): add it to `vendor/modules.txt` under its module and run `vendor-sync.py` again.
- A new API of upstream's can read one state where we have two. `debug.traceCall` (1.9.21) took a single state, and our `EthAPIState` holds the public and the private one. Its fallback path also leaves the header nil, which the EVM context needs: set it from the block.
- Upstream's tests can need what our chain rules forbid. The simulated backend's block gas limit of 10 million can not commit at all here (`MinGasLimit` is 180 million), so a test copied from upstream has to use a limit we accept.
- Do not edit files while the verification chain runs: a half finished edit made its vet step fail, and the whole run had to be thrown away.
- A package which upstream splits out can leave a helper of ours behind in a non-test file. 1.9.22 moved RLPx to `p2p/rlpx` and put the transport in `p2p/transport.go`; our `p2p/server_transport.go` (a test transport which `NewPeer` takes) wrapped the old type, and had to be written again on `rlpxTransport`. Search for the types a split removes before building.
- Do not take a new package whose dependencies you don't take. 1.9.22's `les/lespay` and `les/utils` need `p2p/nodestate`, which goes with the light server's client pool rewrite: with `les` kept as ours they are dead code which does not build. Remove them, and say so in the pull request.
- A refactor of a function we extended reaches the extension without a conflict. 1.9.22's dynamic pivot changed `fetchHeight` to `fetchHead` and took the pivot out of `processHeaders`, and our Raft `syncWithPeerUntil` (no caller) failed to build. Dead code still has to compile.
- Resolving import conflicts with `ours` or `both` leaves unused or missing imports in test files, which `go build` does not show. Run `go vet ./...` after the last edit and read the `vet:` lines: the first chain of 1.9.22 stopped on two of them.
- A new config key of upstream's breaks the way back: a config file written by 1.9.22 (it has `GPO.MaxPrice`) does not load in 1.9.21 or earlier, and files of earlier releases load in 1.9.22. Say it in the release notes.
- An upstream test with hashes written down is only valid for upstream's data. 1.9.23's snapshot generator tests name the hashes of the nodes of an account trie, and an account of ours has SmiloPay and a block number, so every hash is another one: one test panicked in `Reference`, and its neighbour deleted a node which was not there and passed. Find the hashes by walking the trie (`NodeIterator`, `Parent()`), and have the test check that the node is in the database before it deletes it.
- A rename of constants is not a rule change, and the way to say so is to check the values. 1.9.23 renamed the EIP-2200 gas constants ("make 2200 in line with spec"); every value is the same, and `params/eip2200_test.go` pins them so that a wrong edit can not pass as a rename.
- A new package of upstream's which replaces a file of ours is taken whole, and the old files go: 1.9.23's `p2p/discover/v5wire` replaces `v5_encoding.go` and `v5_session.go`, and the replay reports the one which differs from upstream's old copy as KEPT. Its callers (`v5_udp.go`) come with the new package.
- Generated bindings follow the API of the package they use. 1.9.23's regenerated checkpoint oracle binding needs `abi.ConvertType`, which comes with upstream's `Unpack`/`UnpackIntoInterface` rework of `accounts/abi`. We keep our `abi`, so we keep the binding and its Solidity source as a pair.
- A new fork of upstream's can be compiled in and off, and say so with a test. EIP-2929 (1.9.24, `YoloV2Block`) changes the gas of state access; go-smilo has a private state which the access list was not tried with, so `params/yolo_inactive_test.go` checks that no network of ours sets the block, and `core/vm/runtime/eip2929_test.go` checks that the switch works (600 gas more for two reads of one slot). Not enabled means not enabled by a test, not by a hope.
- A release can remove a function the other repository uses. 1.9.24 removed `common.ToHex`, and the Docker specs (the regression repository) did not compile: its branch of the same name (`feature/geth-1.9.24`) carries the fix, and has to be merged no later than ours.
- A helper which reformats command output can hide the lines a check looks for. `go vet` came back as `Go vet: 1 issues`, my filter for `vet:` lines saw nothing, and two test files which did not compile passed for a while. Use `rtk proxy go vet ./... | grep '^vet:'`.
- A file of ours can be ahead of upstream's in one place and behind in another. Our `core/rawdb/chain_iterator.go` had two later fixes (the tail of the tx index is written even when the last batch is empty) and not 1.9.24's hashing: upstream's file is the base, our two fixes are put on it.
- A change of the snapshot journal format is a change of the upgrade path even when the database of the chain has not changed: with `--snapshot` the older release rebuilds the snapshot. Test old, new, old, new on one data directory.
- The command wrapper also cuts `git log` to 50 lines. 1.9.25 has 58 commits, and the list I read missed the one with EIP-2565 and the split of `vm.Context`. Use `rtk proxy git log` (or `rev-list | wc -l` to check the count) when a list has to be complete.
- A release can wrap errors that callers compare. go-ethereum 1.9.25 (`#21869`) returns `fmt.Errorf("%w: address ...", ErrNonceTooLow)` and the like, and its callers use `errors.Is`. Ours had `err == core.ErrIntrinsicGas` in the simulated backend (the estimate of a contract deployment failed with `intrinsic gas too low`, which `TestGolangBindings` shows) and `switch err { case core.ErrNonceTooLow ... }` in the miner (no test: a too high nonce shifted instead of skipping the account). A conflict resolved as ours leaves such lines unchanged. After a release which wraps errors, search for `== core.Err`, `!= Err` and `case core.Err` in code we kept.
- Upstream's tests have go-ethereum's numbers in them. `TestStateProcessorErrors` has the transaction hashes, a block gas limit of 4.7 million (go-smilo's genesis has 210 million) and the message of the balance check (go-smilo checks SmiloPay first). `TestHdPathIteration` has coin type 60 (ours is 20080914). Change the test to go-smilo's value, and keep what it tests: the wrapped balance error has a test of its own (`TestInsufficientFundsErrorNamesTheAccount`).
- A third party package in `vendor/` can be built against go-ethereum and break when go-ethereum moves. 1.9.25 changed `bind.SignerFn` (`#21356`) and `github.com/orinocopay/go-etherutils`, which had no release since 2018, stopped compiling, in a package nobody changes. We use two of its functions (`StringToWei`, `WeiToString`); they are in `cmn/etherutils` now, with the license header and the tests, and the module is gone. `go build ./...` after the vendor bump finds it; `go vet` does too.
- A value which a handler keeps between the items of a request needs the same scope as the item before it. CVE-2020-26264: `header` was declared inside the loop over the requests of a `GetProofsV2` message, and `lastBHash` and `root` outside it, so a second request for the same block found `header` nil and the warning dereferenced it. Upstream's fix moves the declaration. The test sends two requests for one block and an account which is not there, and panics without the fix.
- `evm.Reset` (1.9.25) replaces the transaction context and the state of an EVM, and does not know our public and private state. Nothing of ours calls it: we make an EVM for each transaction. A caller which wants it has to set both states too.
- A package which we keep a generation behind has to be restored whole, not merged: go-ethereum 1.10.0 deletes `les/serverpool.go` and `p2p/discv5` (replaced by `vflux` and by ENR discovery), and the replay leaves what we changed of them next to the deleted rest, which does not build. `git checkout HEAD -- <dir>`, remove the new files of upstream's rewrite, and fix only what the compiler asks: for `les` that was the downloader (`ethVersion` is 64 now: the downloader refuses 63, and the test peers were dropped without an error in the log), the lazy queue of the client pool, the filter API and the lost topic discovery.
- A kept package can need a method which upstream's version of another package has grown: `light.OdrBackend` got `RetrieveTxStatus` in `light/odr.go`, and `les` does not have it. When a merged file adds to an interface which a kept package implements, undo the addition.
- Test helpers have go-ethereum's names for flags and values in them. `runGeth` found the etherbase by `--etherbase` and upstream renamed it `--miner.etherbase`, so four console tests expected an empty coinbase and failed on the output, not on the flag. Find the source of a mismatch (`test_cmd.go` prints both texts) before changing an expectation.
- Positional literals of `params.ChainConfig` (`AllEthashProtocolChanges`, `TestChainConfig`, `SmiloTestChainConfig`) break silently when a field is added: 1.10.0 adds `BerlinBlock` before `YoloV3Block`, and `go build` finds it only because the types differ. Count the `nil`s.
- The typed transactions of 1.10.0 (EIP-2718, EIP-2930) need the Berlin fork, and no network of go-smilo has it. Upstream's tests which use them have to be changed: sign legacy transactions, or take a copy of `AllEthashProtocolChanges` with `IstanbulBlock` and `BerlinBlock` set (`berlinTestConfig` in `core/blockchain_test.go`). A fork before Berlin which is not set makes `MustCommit` panic with `unsupported fork ordering`.
- Private transactions are legacy transactions: `IsPrivate` is `V == 37 || V == 38`, and a typed transaction has the parity of the signature (0 or 1) in V. `SetPrivate` does nothing to a typed one.
- Read the advisories of go-ethereum with their ranges before a step, and check the code, not the range. CVE-2021-39137 (1.10.0 to 1.10.7: RETURNDATA corrupted when the identity precompile has overlapping input and output) hit mainnet. go-smilo does not have it, because its `dataCopy.Run` returns a copy since CVE-2020-26241; `TestIdentityPrecompileWithOverlappingOutput` keeps it so, and fails with the copy taken out.
- The regression repository builds with `build/regression.mod`, which is not `go.mod`: after a vendor bump `make test-regression` fails to build (`undefined: crypto.HashData`) until `GOFLAGS=-mod=mod go get -modfile=build/regression.mod github.com/ethereum/go-ethereum@<version>` has moved it. Run it before the specs, not after the first failure.
- `go build ./cmd/geth` in the root of the repository leaves a `geth` binary there: it shows as untracked. Build into the scratch directory with `-o`.

## Consensus code

**TLDR:** an engine is stopped and started again in normal operation, and most bugs we found live there.

- The miner stops the engine when a sync starts and starts it afterwards, on the same objects. State, flags and timers survive.
- Stop timers after the event loop has ended, not before: the loop starts new ones while it works.
- Count a goroutine in a `WaitGroup` before starting it, not inside it.
- Never send on a channel while holding a mutex, unless the send can't block. Nobody may be receiving after a stop.
- Take a message out of a queue only once you are sure to handle it.
- Every engine has to check that a proposed block extends the head of the chain. None of ours did.
- A fix in one engine is probably needed in the other three. Look at all four: Sport, SportDAO, Istanbul, Tendermint.

## Tests

**TLDR:** a test which has not failed proves nothing, and a flaky test is a bug until shown otherwise.

- An old test hung in CI once in many runs: it sent on an abort channel which nobody reads when the work is already done. Callers `close` such a channel. A test should do what callers do.
- Get the test vectors first: `git submodule update --init src/blockchain/smilobft/tests/testdata`. Without them those tests run nothing and still pass. We found this when CI failed on 1.9.8 after a green run here.
- Our vectors are from 2019 and have no Istanbul entries. Upstream switching on an Istanbul case made every one fail.
- A test network must take its ports below the system's own range (`/proc/sys/net/ipv4/ip_local_port_range`), or an outgoing connection can take one before the node binds it.
- Run every new test without the fix first. A test for CVE-2020-26265 passed without it, and a first timer test held the engine in the wrong place.
- Of three failures which looked flaky, two were bugs in the node (a dropped message, a deadlock) and one in a Docker spec. We first raised a timeout for the dropped message, which hid nothing and fixed nothing.
- A new Docker network needs about 26 seconds for its first block, sometimes 75. A spec has to wait for it before changing the validators.
- Until `v1.9.7.4` the Docker specs ran only Sport. Check which engines a suite really starts.
- Consensus tests need one process each: `.github/scripts/consensus-tests.sh`.
- The live-network groups of `consensus/test` are the ones which send transactions through the RPC API and the contract bindings, and no unit test does. Run `consensus-tests.sh test` for the groups `contract` and `base` (they take minutes; the exact lists are in the matrix of `.github/workflows/ci.yml`) before the first push of a step which touches signing, the RPC API or `accounts/abi/bind`. 1.10.0 was pushed without them and CI found the fault.
- Run a new upstream test package many times before the push (`go test -count=40 <pkg>`): CI is the first place a 3% flake shows. `TestSyncNoStorageAndOneCodeCappedPeer` of `eth/protocols/snap` (1.10.0) counts requests and wants fewer than 100; it got 101 to 114 in 9 of 300 runs. Our copy allows 250 (no dedup is 3000); 600 of 600 runs pass.
- Upstream's snap sync tests are timing tests: besides the request counter above, `TestSyncBloatedProof` closes a channel shared by all peers at each failed delivery and can panic with `close of closed channel`. Our copy closes through `closeCancel`. Expect more of these in the 1.10.x steps (run the package under load: `GOMAXPROCS=2` and several processes at once).
- go-ethereum 1.10.0 refuses over RPC a transaction signed without the chain id. Our `accounts/abi/bind` still hands the transactor a signer and signed with `HomesteadSigner`: `Transact` takes the chain id from the backend now (`signerFor`). Look for `HomesteadSigner{}` in code which sends over RPC. A test which adds to the pool directly (`TxPool().AddLocal`) does not need it.
- The `start-stop` groups take 46 to 49 minutes. Compare with earlier runs before calling a run stuck. A single test is killed after 40 minutes.
- Running the tests can leave `_bindtest*` directories behind. Add files by name, never `git add -A`.
- Repeating a heavy test hundreds of times can run a shared machine out of memory.
- A test can fail by chance of the process: the snapshot's bloom filter picks random byte offsets at start, so `-count` repeats don't vary them. Force the values to reproduce. 1.9.13's tests for stale layers failed about one run in 25.
- The `eth/downloader` tests can hang when the machine is loaded: two of six runs of `v1.9.11.0`'s code at once hung in the throttling tests. Before blaming a step, run the same load on the release before it.
- Two upstream timing tests failed on the `master` run of 1.9.15, one in each of two reruns, and passed on the same tree before and after: `TestEndToEndV5` of `p2p/discover` (a lookup which ends before it found its target) and `TestSimulation` of `whisper/whisperv6` (a 50 second timeout). Their code is identical to go-ethereum 1.9.15's, and neither failed here: 30 runs of the first, 18 of the second, six of them with the CPUs busy. Compare the code with upstream before rerunning only the failed job, and say so in the report.
- Start the plain modes too and send a transaction. No go-smilo Clique chain ever got past block 1, and `--dev` mined nothing: the engine signed the hash of a hash. Clique's own tests sign with their own function, so they passed. Test a signing path with a function which hashes, as a wallet does.
- A test whose matcher times out reports empty output. Before reading a failure as the bug, check that the test passes with the fix: one of ours failed both ways.
- A flag which no test turns on can be broken for years. `--permissioned` refused every listed node, and the node panicked when it stopped.
- To check that a test guards a change, remove the whole behaviour. Reverting half of upstream's dialer left a test passing for the wrong reason.
- Run a new test many times on one CPU too (`-cpu=1 -count=100`). One of ours passed here and failed 79 of 100 that way: `personal.newAccount` returns before the account manager has the account.
- A pipe hides a test's exit status: `go test | grep` succeeds when the tests fail to build. Use `set -o pipefail` before a commit which depends on it.
- Loading something is not using it. A test which loaded every console extension passed while the commands crashed.
- Throw every kind of argument at what users type into: `console/robustness_test.go` found a timer and a printer crash after the known ones were fixed.
- blackbox can come up without its socket, which failed the end to end test twice on CI. Its server start defers a removal of the socket path and creates the socket in a goroutine (`src/server/server.go` of Smilo-blackbox). When the removal runs second, the socket is gone and blackbox runs on. The test restarts it. The fix is Smilo-blackbox pull request #32; go-smilo ships built binaries (`build/third-party`), so it reaches nodes only once those are rebuilt, and until then a real node may need a restart too.
- Run every CI group which can reach what you changed, before the push, not only the test you expect to matter. After 1.9.19 the restart test passed locally and `consensus (base)` failed on `TestDynamicRpcs` in CI. The groups are in `.github/workflows/ci.yml`, and `.github/scripts/consensus-tests.sh test '<regex>'` runs one test.
- Measure a flake on the code before the change as well as on the new code. `TestHTTPNodeRPC` failed once on CI in 1.9.19: 600 runs under load (4 processes of 150) failed once on 1.9.18's code and never on 1.9.19's, which settled that it is not new. Build both test binaries and run them side by side.
- Diagnostics of an editor on the files can be stale after a big merge: the compiler, `go vet ./...` and the tests decide.

## Merging and releasing

**TLDR:** one pull request at a time, and claim only what the tagged commit does.

- Merging cancels the run on `master` which is still going. Let it finish when it covers something new.
- `gh pr edit` fails on this repository with a Projects (classic) error. Put what has to last into the merge commit message.
- A branch of the regression repository with the same name is picked up by CI. Merge it no later than the go-smilo branch.
- Write release notes against the tagged commit, and check each line there.
- When a flaw is found, add it to the known issues of the releases which have it.
- "Found by reading the code" is not the same as reproduced. Reproduce it before saying which parts it affects: a timer bug we listed for three engines was in all four.
- `gh run rerun <id> --failed` runs the failed jobs again and the `ci` check with them. Use it for a failure shown to be a timing test of upstream's, not for one nobody has read.
