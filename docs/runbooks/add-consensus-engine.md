# Add a consensus engine

**TLDR:** one engine, one branch named after the engine, one pull request, one tag. The pull request holds everything the engine needs to work: the prerequisites in the node, the engine, its tests, the docs. Never a half engine, never two engines in one pull request. Each round has two adversarial reviews, one of the plan before the code and one of the code after it.

The candidates and the research are in the issues of the label `consensus-engine` (tracking issue #238). Read [Fees and SmiloPay](../fees.md) and the [upgrade gotchas](../upgrade-gotchas.md) first. The gotchas which are only about adding engines are at the end of this file.

## Rules of a round

- Branch: `feature/<engine>` (for the first one `feature/qbft`). The prerequisite work an engine needs goes into that same branch and pull request, with its own commit.
- The pull request is only opened when the engine runs: the live network tests of the engine passed on the head commit, the unit tests pass, the regression specs (`src/blockchain/regression`, branch of the same name, merged first) pass.
- Commits, pull requests and tags carry no AI attribution. The author is the person of the repository (`git config user.name` and `user.email` must be the real ones; never a placeholder).
- Tag: the next `v<geth>.<n>` of [Releases and tags](../releases.md), with the engine named in the line of the release and in the title of the GitHub release.
- Say in the pull request what was not verified. Do not call something verified which only compiled.
- Plans and research stay in `docs/local` (git ignored). The runbook, the gotchas and the user facing docs are committed.

## 1. Plan

- Read the issue of the engine. It is research: every claim in it is a lead, not a fact. Check each claim you rely on against the code and against the paper or the upstream source, and write down what you could not check.
- Find what the node must have before the engine can work (the issue has a "Prerequisites" or "Fit with go-smilo" section). Those are part of the round.
- Write the plan in `docs/local/<engine>-plan.md`: the files, the header or message format, the genesis keys, the p2p capability, the tests, the order of the work.
- Data flow check (the data engineer pass): follow one block from the proposer to the database and to a syncing node, and one message from the sender to the handler. For each hop write what it reads and writes, what it costs (lookups of the database, signature checks, allocations per message) and where it is repeated for no reason. A header check which needs state, or a lookup per message which can be a cache, is found here and not in the profile.
- Adversarial review of the plan: a fresh reviewer gets the plan and the code, and no conclusion. It must mark every finding verified (with `file:line`) or unverified. Read its report as data: verify each finding you act on yourself.

## 2. Build

- Prerequisites first, in their own commits, each with its tests.
- The engine in its own package under `consensus/`, selected by a key of the genesis `config`. A new genesis key needs a line in `cmd/geth/testdata/config-keys.txt`.
- Nothing may change the hash or the RLP of the header or the state root of an existing chain: the golden tests (`core/types/header_golden_test.go`, `genesis_golden_test.go`, `core/state/state_roots_test.go`) pass unchanged.
- Messages go over the capability of the engine next to `eth` (`eth/protocols/eth/engine_channel.go`), never on an `eth` message code.
- Add the engine to `consensus/protocol.go` tables and to `eth/protocol_tables_test.go`.

## 3. Test

- Unit tests of every rule, a test which fails when the rule is removed (mutate it by hand and look), and tests of the wrong input: bad signature, wrong round, stale message, duplicate, too few seals, too many.
- A network test in process (the `consensus/test` style harness, run only through the script) and a Docker spec in the regression repository.
- Byzantine tests under the tag `faulty` when the engine has rules against Byzantine validators.
- Coverage: run `go test -cover` on the packages of the engine before and after and write both numbers in the pull request. The number must go up for the packages the round touches.
- Live tests of CLAUDE.md on the head commit (the six groups of the `consensus` matrix of `.github/workflows/ci.yml`), then the whole unit sweep with `-timeout 30m`.

## Docs which every engine updates

The pull request is not complete until the docs say what the engine is. In the same pull request:

- The `README.md` of the repository (the list of consensus engines and features).
- The `docs/` of the repository: the genesis example and the keys of the engine, the validators' runbook, `docs/releases.md`, `docs/upgrade-gotchas.md`, and the pages which list the engines.
- The website, repository `smilofoundation/smilo.foundation-website`, branch `dev`: `docs/Consensus/Consensus.md` and every other page which links to the consensus engines or to the features of Smilo (search the repository for the names of the existing engines: `Istanbul`, `Sport`, `Tendermint`, and for the list of features). It is a separate repository, so it has its own branch with the name of the engine and its own pull request, opened together with the go-smilo one and merged no later than it, the way the regression repository is.
- The website is served from `gh-pages`: merging the pull request into `dev` does not change the live site. After the merge, build the site and push the build to `gh-pages` (the way that repository's README describes; read it each time, do not assume the commands), then open the live page and check that the new text is there (fetch it, and compare with the source). A release is not finished until the live site shows the engine. Write in the pull request of go-smilo which page was checked and when.
- The text says what works and what was not verified: no feature is announced which the tests do not show.

## 4. Review, merge, tag

- Adversarial review of the code: a fresh reviewer, the diff and the plan, asked to break it. Fix what is real, write down what is not, and answer each finding in the pull request.
- Pull request, wait for `ci`, merge with a merge commit (the regression repository first), tag on the merge commit, GitHub release with the notes, `docs/releases.md` line in its own commit before the merge (`params.TestVersionNumbersAreTheLastRelease`).
- Close the issue of the engine once the tag is released: `gh issue close <n> --comment "Released in <tag>: <what works, what was not verified>"`. Tick the engine in the tracking issue #238 (edit its checklist). An issue whose engine is only partly done (for example the optional parts of its task list) stays open, with a comment which says what is left.

## Gotchas

Each entry: what bit, how it was found, what to do. Add to this list in every round.

### Engine selection

- **The default engine accepts every block.** `eth.CreateConsensusEngine` ended in `ethash.NewFullFaker()` for any genesis without an engine key, because `ethconfig.Config.PowMode` is 0 (`ModeNormal`) by default and the switch sends everything not named to `FullFake`. A typo in an engine key started a node which verifies nothing (round of QBFT, the engine guard). Found by reading `eth/backend.go`; the issue #227 had it, the review confirmed it.
- **`ethash: {}` is not an engine.** Built-in configs (`MainnetChainConfig`, `TestChainConfig`, `AllEthashProtocolChanges`, `SmiloTestChainConfig`) carry `Ethash: new(EthashConfig)` and no other engine. Count only Clique, Sport, SportDAO, Istanbul, Tendermint (and the new engines) as engines.
- **`PowMode = 0` is in every dumped config.** `geth dumpconfig` writes `PowMode = 0` in `[Eth]` and `[Eth.Ethash]`. Zero must stay "not set", never "refuse", or every config file of a chain with a terminal total difficulty stops working.
- **Two `PowMode` fields, two enums with different numbers.** `ethconfig.Mode` is Normal, Shared, Test, Fake, FullFake (0 to 4); `ethash.Mode` is Normal, Test, Fake, FullFake (0 to 3). `CreateConsensusEngine` reads only `ethconfig.Config.PowMode`; the field `Ethash.PowMode` is never read, so tests which set `Ethash: ethash.Config{PowMode: ethash.ModeFake}` ran on the full faker all the time. Do not alias or renumber: old files would change meaning.
- **`les` does not wrap the engine.** `eth.New` calls `beacon.Wrap`, `les.New` calls `CreateConsensusEngine` and does not.
- **`ModeFake` is nearly as permissive as `FullFake` on an `isSmilo` chain.** `consensus/ethash` returns early from `verifyHeader` and `verifySeal` when `chain.Config().IsSmilo`, and `isSmilo` defaults to true for a genesis file without the key (`cmd/geth/chaincmd.go`).
- **A test which builds a node must name its engine.** After the guard a test with `eth.DefaultConfig` and no genesis (Mainnet config, no terminal total difficulty) has no engine. Give it the explicit fake mode of the tests, not a real engine section.

### Process

- The review agent writes "verified" in its reports. Verify the findings you act on yourself, with the command that shows it, before you write them in a pull request.
- `search_text` of the code index treats a regex with `|` badly in some cases (zero results where a plain query finds them). Check with a second query before you believe zero.

### The first engine (QBFT)

- **A copied package carries the old logic's tests.** `consensus/qbft` started as a copy of `consensus/istanbul/{core,backend}` (it compiled and its tests passed at once). The tests of the copy test the lock of IBFT: delete them with the logic they test and write the new ones, do not edit them until they pass.
- **A test which passes on the first run proves nothing yet.** The tests of the core passed at once; removing each rule by hand (the justification check, the highest prepared block, the quorum, the seal check) showed that two of the first tests did not notice: one passed also when a block was proposed rounds late, one did not look at a redundant check. Do the removal for every rule and tighten the test until it fails.
- **Check the same property at the network, not only in the unit.** The unit tests said the rules were right; the four `geth` processes of `consensus/e2e` said the engine, the capability, the genesis tool and the header all work together (`make test-e2e`, `TEST_MODE=blackbox`).
- **The live consensus tests need disk.** The Go build cache of this machine was 138 GB at 28 GB free: `go clean -cache` before the live tests (they build every test).
- **The tag follows `v<geth>.<n>`:** `params.TestVersionNumbersAreTheLastRelease` reads the tag from `docs/releases.md`. The name of the engine goes into the line of the release, the annotation of the tag and the title of the GitHub release, not into the tag name.
- **A timer which fired posts its event after the node moved on.** The event of an expired round timer waits in the queue; if the node changed round for another reason (F+1 validators were past it) the old event ended the new round at once, and a validator skipped rounds it never waited for. Found only when the test of a prepared block was run in twelve processes at once on a machine with a load of 40 (`GOMAXPROCS=2`, `-test.count`): it passed 100 of 100 alone. Every timer event carries the height and the round of its timer and is dropped when they are not the current ones. Stress every consensus test like that before the pull request (compile with `go test -c`, run the binary in parallel).
- **A test network must propagate the committed block.** A validator which was not in the round of the quorum learns the block from the block sync of the node, not from the consensus messages; a harness which only delivers consensus messages leaves it behind for ever and the test times out. That is the harness, not the protocol.
- **Commit before you break a rule on purpose.** The mutation run restored a file with `git checkout`, which also threw away an uncommitted edit of it. Commit (or copy to /tmp) first, restore from the copy.
- **The review found two ways to stop the chain for good, with a single Byzantine validator, which 40 tests did not:** a round above 2^64 which `Uint64()` truncates to a small one (a message of another round under the name of the real one), and a proposal which was prepared without being executed (a wrong state root which no node can import, and which every later justification must carry). Ask the review for a scratch test that reproduces each claim; a claim without one is a lead.
- **Every number which comes from the network is a bound to check:** rounds, heights, lengths of lists, number of seals, size of caches and backlogs. List them when you read the messages of the engine, and give each a test with a value just above the bound.

### The second engine (HotStuff)

- **Review the plan before the code:** the review of the plan of HotStuff found a safety hole (a justification which is not for the proposed block) which the first version of the plan had and which would have been built. It took ten minutes. Do it for every engine.
- **A copy of the first engine is a base, not a result:** the HotStuff core was written fresh in the files of the QBFT core (envelope, event loop, backlog, request handling kept), and the tests are the ones of the rules of the new engine; the backend is the QBFT backend with the digest, the capability and the protocol table renamed, plus what the engine needs (a send to one validator, a file for the safety data). The shared header functions keep the name QBFT: renaming them is a refactor of its own.
- **Run the other engines' suites after a shared change:** `Header.Hash` and the protocol tables are shared; `core/types`, `eth` and `consensus/e2e` ran on the branch.

### The third round (removing the proof of work, #227 step 2)

- **A removal needs the whole package of every command and test it touches, not the tests you wrote:** `TestAppHasTheCommandsOfGoSmilo` still listed the removed commands. The review found it; running `go test ./cmd/geth/` once would have. After a change, run the complete package of each file you edited.
- **Never write "coverage goes up" before measuring:** the PR text said the coverage of `consensus/ethash` went up after 4,000 lines of well tested code were removed; it went from 64.2% to 59.0%. Measure the before on a worktree of the parent commit (`git worktree add /tmp/base-wt <sha>`), and write both numbers.
- **A removal keeps what old files and command lines name:** the config keys and flags stayed as no-ops (`TestConfigKeys` refuses a new key, the node refuses an unknown one in a config file). Test that they stay.
- **Docs claims are claims:** the first version of the notes said which `PowMode` numbers were refused and where the real proof of work had run; the review checked both against the code and both were wrong. Check each sentence of a gotcha against the code before the commit.
- **A paper which cannot be fetched is a blocker, not a detail:** HotStuff-2's paper is on a site which refuses automated fetches (HTTP 403); the engine was not built from a blog summary. Ask for the paper, do not work around the refusal (a spoofed user agent was refused by the permission layer, rightly).
- **A flake found in the sweep of a branch can be older than the branch:** `ethclient` `TestSendTransactionSyncTimeout` failed in the HotStuff sweep; the same stress on master failed too. Reproduce it under load (16 processes, `GOMAXPROCS=2`) on master and on the branch, print the real error (it was "nonce too low", not the timeout the test expects), then fix it and write it in `docs/flakes.md`.
- **`gh pr edit` can fail on the classic projects API:** use `gh api -X PATCH repos/<repo>/pulls/<n> -F body=@file` and read the body back to check it changed.
- **The CI regression job takes 60 to 90 minutes:** do the local verification before the pull request is opened, and plan the next round while it runs, in its own worktree (`git worktree add -b <branch> /tmp/<name> origin/master`); do not touch a worktree while its live tests run.

### The fourth round (Raft, #229)

- **Read what the library asks of the application before the plan, not after:** the plan review found the hand-off race of the miner (the worker writes the block `Seal` returns, later than the engine's own apply loop: two writers of one height, and the fork choice reorgs by chance at equal difficulty), a `Seal` which returned at once and never ran again (the worker builds only on a head event), a log compacted behind a chain whose state is flushed once an hour, and the life of the engine under the miner (the miner stops the engine at the first download). Each became a rule of the code and a test.
- **A signature is not a hash of the block unless it has one form:** `crypto.SigToPub` accepts the other form of a signature (high s, the other v), which anyone can make from a signed block; in a header which is hashed with its signature that is a second block of the same height with another hash, and the fork choice takes it half of the time. Check low s and v in 0 or 1 (`ValidateSignatureValues`) where the signer is recovered. The mutation run had a mutant of the check survive only because the test lived in another package than the one the script ran: read what a mutant run says it ran.
- **A checksum must cover the length:** a record log whose CRC covers the body but not the length field cuts the log at the first flipped bit of a length in the middle of the file, and every record behind it (the promises of the node) is silently lost. Check the header on its own, a short file is a torn tail, zeros at the end are a torn tail, anything else which does not read is refused.
- **A library which panics on bad input needs its input checked at the door:** `MemoryStorage.Append` panics on a hole, a nil `Snapshot` pointer of a wire message is a nil dereference in a handler. Test a message with each pointer empty, and check a log for holes before it is given to the library.
- **`Start` must not return an error to a miner which panics on one** (`miner/worker.go`): a corrupt log is a member which says `failed` and does not take part.
- **The mutants which survive are the ones to read:** three of the survivors were equivalent (the library drops a proposal of a follower; a restart which bootstraps again only logs a warning), two were rules which no test could see (an order to campaign is invisible to a node which is already a pre-candidate: send it to a follower). A table test of a set which the code does not consult does not kill the mutant which stops consulting it.
- **`go get` of a library into a `go.mod` which is not self consistent upgrades everything:** it went from `go 1.22` to `go 1.25.0` and 135 lines. Add the lines by hand (`go.mod`, `go.sum` in place, `vendor/modules.txt`, the files of the vendor dir from a scratch module vendored with `go mod vendor`), keep the old versions of the shared dependencies, and let the build and the sweep say whether it works. The old copy of `gogo/protobuf` in `vendor/` was not in `modules.txt` (so unusable) and was replaced.
- **The e2e harness sends its private transaction with gas price 0 from node 0:** a node does not take such a transaction from the network (the limit of its pool), so with a fixed leader it never arrives. Send from the leader.
- **The docs claim to prove:** "run in archive mode" came from the review; `TestHeadAfterACrash` is the proof (the head of a real blockchain goes back after a crash with the default cache, not with `TrieDirtyDisabled`).

### The fifth round (Jolteon, #218)

- **Read a paper from its HTML version when the PDF will not give text:** arXiv serves `arxiv.org/html/<id>v<n>` with the pseudocode as text; the PDF came back as binary. The protocol of the engine was taken from there, quoted in the plan; HotStuff-2's paper (eprint) still answers 403 to automated fetches and is not built from a summary.
- **A chained engine needs the head to be the engine's, and the sync of the node will fight it:** every head which is a block of the highest QC is, for a short time, ahead of or behind the head of a peer by a block, and `chainSyncer.nextSyncOp` starts the downloader for any peer ahead (eth/69 reports the number only: `peerTD` adds the difference). A sync stops the miner, and the miner stops the engine: the validators dropped out of consensus, the downloader dropped peers ("peer is stalling"), and the chain made a block in 40 seconds. The fix is `consensus.SyncSlack`, an optional engine interface: peers ahead by up to the slack are in step. Look at the log of a real run (`--verbosity 5` in the e2e harness) before thinking a protocol is slow.
- **Difficulty 1 for every block:** a difficulty by the round (so that the total difficulty prefers the later QC) looked right for the fork choice and broke the sync heuristics, which assume 1 per block. The engine owns the head and puts it back; the total difficulty is not asked.
- **Fields the state depends on are final at `Prepare`:** the worker executes the block with the header it has (the time, the coinbase, the difficulty are visible to the EVM); `Seal` may only change what the state does not see, here the extra data (round, QC, TC, seal). A block whose time is changed at `Seal` has a state root which is not its own.
- **`InsertBlockWithoutSetHead` never adds to `gcproc`:** the trie flush of a full node is driven by the time spent on canonical inserts, so an engine which keeps side blocks until they are certified never wrote its state until the memory was full, and a crash gave the genesis. One line in `core/blockchain.go`, with a test on a real blockchain (`TestStateIsFlushedForSideBlocks`; the snapshot of the node still brings a crash back to its own disk layer: archive mode keeps the head).
- **Two rules which say the same thing hide each other from a mutation run:** the rule of the header (a round after the QC) and the voting rule of the core refuse the same proposals, and so the mutants of the core rule survived until the core was tested alone, with a host which does not check the header (`noVerify`), and with the state of the core brought to the round where the rule is reached (an earlier return on the round hid the rule: a proposal of a round the core is not in is dropped before it).
- **The time of a block is not a rule of the header, and not nothing:** the header rules must give the same answer whenever a block is looked at (the apply loop of an engine can not have a clock), so a block ten years ahead is valid. The validators do not vote for a block far ahead of their clock, and so it is never certified. A test with a block a day ahead shows both.
- **A table which one sender can fill is a denial of service:** votes by (round, hash) with a cap on the table let one validator block every leader; count one vote of a validator in a round. The same for a request which costs an encoding (GET-BLOCK: once for a block to a validator in half a second).
- **A promise is in memory only when it is on disk:** a timeout whose write failed was kept as sent in memory, and the next send of it left with nothing on disk. Set the promise after the write, undo it when the write fails.
- **`gh pr update-branch` is not a command:** `gh api -X PUT repos/<repo>/pulls/<n>/update-branch` brings a pull request up to date with master.
- **A spec which started nodes with `dockernodes.Start` had no retry for a host port which docker could not bind:** `SFS-RAFT-03` failed in the CI of the Jolteon pull request with "Bind for 127.0.0.1:41591 failed: port is already allocated", in a `BeforeEach`: not a failure of any engine. `container.Start` had the retry (the note in CLAUDE.md), `dockernodes.Start` had not. When a spec of an engine you did not touch fails in a `BeforeEach`, read the error before the code: and when the fix is in the regression repository, merge it first and delete the branch of the same name which is merged (CI takes the branch of the same name if it exists, else master), then rerun the failed jobs.

### The sixth round (MonadBFT, #221)

- **Save the paper as text before the plan review, and give it to the reviewer:** the fetch agent could only paraphrase the HTML (a quoting limit) and truncated it; `pdftotext` of the PDF (saved by the fetch tool in its `tool-results` directory) gave the whole text, with the pseudocode and the lemma proofs, and the plan reviewer found what the paraphrase had lost (the timeout vote is a vote in the timeout's view; `IncrementView` as written would abort a proposal after a TC). Keep the text next to the plan (`/tmp/<engine>-review/paper.txt`) and say in the docs which parts were not read.
- **A dedupe key built from a flag of the message code is a bug waiting:** `tc.View*2 + code&1` was the same for the two requests of one TC (5 and 7 are both odd), so a validator which got the NE request first never sent the block. The test which cleared the key used the same formula, and passed. Build a key from the whole code, and test the second message after the first.
- **A table test of a rule which a map hides passes for the wrong reason:** the test of "one NE in a view" went through a dedupe of the request before the rule was reached, the test of a TC from another scene was ignored (the TC did not verify in that scene), the test of a request from a non-leader used a TC of another scene. A test which expects "nothing happened" has to show that the thing it tests was reached: assert the positive case with the same setup.
- **An invalid certificate is an error, not a silent drop:** the handler returns an error and the engine channel drops the peer; a message which is only stale (a view behind, a duplicate) is ignored without an error. `HandleMessage` returning an error for what is only late would drop an honest peer.
- **A review of the plan which fetches the paper is worth the time:** the reviewer read Lemma 4 and Lemma 5 and found that the safety data of Jolteon (round, vote, QC) is not enough for MonadBFT (the local tip and the proposal ids voted for are what the lemmas stand on), before a line of code.
- **`go vet` on the whole tree is not a test of one package:** `go build ./...` in a worktree which holds the copy of the regression repository (untracked, for the Docker run) fails on its vendored docker; use `./src/blockchain/smilobft/...`.
- **A flake in a docs-only pull request is still a flake:** `eth/downloader` `TestMultiSynchronisation68Snap` ("peer is stalling") failed once in the unit job of a pull request which changed only a markdown file; 30 runs at `GOMAXPROCS=2`, six at a time, did not reproduce it. It is in the list of flakes which are unexplained. Rerun the failed jobs (`gh run rerun <id> --failed`), and say so in the pull request.

