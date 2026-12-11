# Update go-smilo to Autonity 0.12.3

**TLDR:** the fixes of the Tendermint engine of Autonity 0.12.3 (v0.12.1 to v0.12.3): the first proposal of a round is the only one considered, an invalid proposal after the propose step no longer makes a second prevote, the timeouts are not stopped in two places which raced, and the caches of messages are larger. **It changes consensus behaviour (what a node prevotes and which proposals it handles): validators of 0.12.1 and 0.12.3 in one network can disagree on what they send.** To be tagged `v1.10.16.5` (0.12.2, which only changes Autonity's testnets, is `v1.10.16.4`).

## Consensus changes

- **A proposal of a round which was processed already is ignored** (`ErrAlreadyProcessed`): the first proposal a node processes for a round is the only one it considers. The same for a proposal of an old round: if a proposal was stored for that round, the next one is ignored.
- **An invalid proposal makes a node prevote nil only if it is still in the propose step**: after its propose timeout it has voted nil already, the second prevote is not sent.
- **Timeouts:** upstream removed the calls which stopped the prevote and precommit timers inside the handlers of the proposal and of the prevotes and precommits (its commit says "Remove problematic timeout stops").
- **Caches:** the engine remembers 150 peers (was 40) and 8192 messages (was 1024).

## Found and fixed here

- **A validator could panic at startup: `could not start SmiloBFT consensus on miner.worker, err: started engine`.** The Docker spec TDM-01-02 hit it on this pull request (the log shows two `BFT consensus will start` lines 2 ms apart). The node's `--mine` start and the head event loop of a validator (`chainHeadEventLoop`, from the 0.10.1 port) both call `Miner.Start`; both see that the miner is not running before either sets it, and the BFT engine refuses a second start. **This is in `v1.10.16.1` to `v1.10.16.4`** (not caused by the 0.12.3 engine changes, which do not touch it). `Miner.Start` now turns mining on with a compare and swap, so one caller starts the engine, and the coinbase has a mutex (a data race on it showed under `-race`). Tests: `TestConcurrentStartsStartTheEngineOnce` (16 concurrent starts: the engine starts once; it starts 16 times without the fix) and `TestStartAfterStopStartsTheEngineAgain`; 750 runs under `-race` pass.

## Not taken

- The lower default block gas limit (go-smilo's miner defaults are its own), the changes of the buffered gauge metrics (go-smilo has none), the name of the snap protocol, the testnet configs.

## CI script

- `consensus-tests.sh` prints, for a failed test, the lines about peers, syncing and the committee before the tail of the log. Reason: `TestAutoMiningForNewSelectedValidator` failed once on the merge of 0.12.1 (a node outside the committee got no block for 140 s) and passed on the rerun and in 28 local runs; the tail of its log did not show why.

## Tests

- New, ours: `TestHandleProposal` has two cases which **fail on the 0.12.1 files**: a second proposal in the same round is ignored (and the first one is kept), an invalid proposal after the propose step sends no prevote.
- Unit tests of all packages: pass, except `TestEthClient/TxInBlockInterrupted` once in the full run (passes 3 of 3 alone; a known race of a cancelled context against the in-process RPC).
- 16 live tests run locally on this branch, all pass: the 9 `TestTendermint*`, the 3 topology tests and the 4 `TestAutoMining*`. The six CI groups run all 25, and the Docker specs, in CI.

## Not verified

- The behaviour with validators of two versions in one network (see the top), no live test of a slow network which makes a node miss its propose timeout.
