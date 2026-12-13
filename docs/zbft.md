# ZBFT

**TLDR:** ZBFT is the consensus engine of issue #252: the Tendermint algorithm with native staking in the node (no contract, no operator key), keys which change every term, a committee drawn at random from them, a proposer chosen by a lottery, penalties for keys which sign two things, and a beacon which makes the seed of the draw. It is the engine with the genesis key `zbft`. [The white paper](zbft-whitepaper.md) says why and how; this page is the reference: the genesis keys, the staking transactions, the node flags, the RPC calls, what the tests show and what is not verified.

## Genesis keys (`config.zbft`)

- `block-period`, `epoch-period` (blocks of an epoch, default 1800), `seat-size` (wei of one seat), `unbonding-period` (blocks), `max-committee-size` (default 100), `stakers` (the stakers of the genesis block: address, seats, BLS key with its proof of possession).
- `transport`: `"engine"` sends the consensus messages over the `zbft` capability of the p2p server next to `eth`, to a few random peers (fanout 8); a node which is not in the committee relays them. `"acn"` is the consensus network of the Tendermint chains (the enodes of the members). **Terms need `"engine"`.**
- `term-length` (blocks, a multiple of the epoch period; 0 = no terms) and `term-freeze` (blocks before a term when the registration of its keys closes, default two epochs). With terms every seat has a key for each term; the committee is made of these keys, one vote each. Each staker lists the keys of the term 0 in `termKeys`.
- `lottery` (needs terms), `lottery-winners` (default 2), `lottery-window-ms` (default 200): the proposer lottery below.
- `slash-equivocation-bps` (default 1000 = 10%), `slash-reveal-bps` (default 10 = 0.1%), `reporter-share-bps` (default 1000 = 10% of what an equivocation burns), `jail-terms` (default 2).
- `recovery-forks`: the social recovery below. Needs terms.

## Staking transactions

Ordinary transactions sent to the reserved account `0x...5a42` (`params.ZBFTStakingAddress`); the node runs them (`core/vm/zbft_staking.go`). A private transaction or a call by CALLCODE, DELEGATECALL or STATICCALL is refused.

- `0x01` bond (the value is a whole number of seats; the first bond registers the BLS key with its proof of possession).
- `0x02` unbond (seats go to a queue and wait the unbonding period; refused if it would leave two or three stakers).
- `0x03` claim (the queue entries which are due, minus debts, plus the reward of a reporter).
- `0x04` term keys (the keys of a term: seal address, BLS key, proof of possession, seal signature; one registration per key, ever; closes `term-freeze` blocks before the term).
- `0x05` evidence of an equivocation (below).

## Node flags (chains with terms)

- `--zbft.keys <file>`: the term keys of the node, a JSON list of `{"term", "seal", "bls"}` (hex). The node signs with the key of the term of the height and changes at the term boundary.
- `--zbft.sealkey <file>`: the seal key of the term 0 (default the node key). `--zbft.payout <address>`: the staker who gets the fees of the blocks this node proposes.
- One node runs one key. A staker with k seats runs k nodes.

## What the engine does

- **Epochs and committee.** The last block of an epoch has the committee of the next one in its header. With terms it is drawn (`consensus/zbft/draw`, `Select`: the top `max-committee-size` of `keccak(tag, seed, key)`, so a key which joins or leaves changes at most one place) from the keys of the term, with the seed of the epoch. Keys proved guilty and stakers in jail are left out; if that would leave a committee which a BFT chain cannot have (two, three or none) the chain keeps them (liveness before penalty).
- **Beacon (the seed).** The seed of the epoch two ahead is made at the end of an epoch from the reveals of the members. A reveal is the BLS signature of the member's term key over `(chain id, epoch, seed of the epoch)`: one key has one signature on one message, so a member can reveal it or not, never choose it. The blocks of an epoch are cut in as many windows as there are members; member i reveals in the window i, the reveal travels as a message (code 0x16 of the `zbft` capability) and the proposer puts it in the header of its block (an optional last field: headers without one encode as before). Checked on every block (window, member, signature, once). A missing reveal is a debt of `slash-reveal-bps` of the stake; three misses in a row jail the staker until the term after next. What is left to a member is one bit: to reveal or to lose the fine. **Every member has that bit, not only the last:** the signatures are fixed in advance, so a member which reveals after others sees what the seed would be with and without its reveal, and a coalition of k members chooses among 2^k seeds. Members reveal in the order of their index, which is the order of the registration of their keys when the term has no more keys than `max-committee-size`. This is a bias, not a proof of randomness; its cost is the fine (0.1% of the stake by default), and the proposer of a block of a window can leave a reveal out (the member is fined for it). An epoch should have at least as many blocks as the committee has members (a member past the length of the epoch has no window; it is not fined), and three times as many keeps every window long enough for a reveal to arrive.
- **Lottery of the proposer** (`lottery`). Each member has a VRF ticket (ECVRF on secp256k1, the seal key) for each round of each height. The members whose ticket is below `winners/n` propose next to the proposer of the round, who is always allowed (a round never has no proposal). Nobody knows who may propose before the parent block exists. The members wait `lottery-window-ms` after the first proposal and prevote the one with the smallest ticket, under the Tendermint rules of locks (a node locked on another value does not change).
- **Penalties.** Debts in wei, taken from the bonded seats by whole seats (bonded first, then the newest of the queue) and from claims below a seat. Evidence of an equivocation (two signed prevotes, two signed precommits or two proposals of one key for one height and round) is a transaction `0x05`, checked on chain with the BLS key of the term key, inside the unbonding period and the term of the key, once per key: the key is guilty, the staker is jailed `jail-terms` terms, 10% of what is burned is the reward of the reporter (`claim`). The core watches the messages it sees and keeps the evidence (`zbft_getEvidence`); it does not send it.
- **Social recovery** (`recovery-forks`). If more than a third of the committee is gone for good, the chain halts: no rule is safe which lets fewer than two thirds of the committee decide on their own. The operators agree on the block **right after the highest head of the nodes which are alive** (all of them must be at that head: a later block can never be reached, the committee which is gone still owns the blocks in between) and put `{"block": H, "members": [{"address": <seal address>, "consensusKey": <BLS key>}], "eject": [<stakers>]}` in the `zbft` config of every node (`geth init` again with the new genesis, then restart each node and connect them again; stop a node with SIGINT, not SIGKILL: a node which is killed rewinds to the last block with a state on disk). The members must be **registered term keys** of the term (the fees of a block go to the staker of its key: a seal address which is not registered makes the blocks invalid). From H to the end of its epoch the committee is the members listed (one, or at least four); the log of the old committee at the height H is dropped once (the new committee signs it afresh), and no evidence is accepted for the height H (the old and the new committee both signed it); at H the stakers in `eject` are jailed, so the epochs after it are drawn without them. It is a hard fork: it changes what the chain replays to, and a node whose head is already above H must not get the fork (nothing refuses it: the node would compute other committees for blocks it has). If the stakers left after the ejection would be two or three, the chain keeps all of them (see above) and halts again at the end of the epoch: eject only if enough remain.

## RPC (`zbft_`)

- `getCommittee(number)`, `getStaker(address)` (seats, queue, debts, jail, unpaid reward, pool), `isGuilty(seal)`, `getEvidence()`, `getBeacon(epoch)` (seed, who revealed), `getMissed(seal)` (misses of reveals in a row).
- The headers of the RPC carry `reveal` when the block has one.

## Safety: what must hold

Agreement of Tendermint (never two committed values at one height) does not depend on who proposes: votes are counted per block hash. It needs:

- **H1** the committee of a height is a deterministic function of the chain before its epoch starts (the seed, the registrations, the draw, the order). Every honest node computes the same one.
- **H2** the adversarial voting power in that committee is at most F (a third, rounded down), and the quorum is `ceil(2P/3)`.
- **H3** a correct node prevotes at most once and precommits at most once in a round.
- **H4** the locks: precommit a value only after a quorum of prevotes for it; prevote another value than the locked one only if the lock round is not above the valid round and a quorum of prevotes backs the valid round.

The lottery makes several proposals possible in a round. The core keeps them apart (one per signer), runs the quorum checks for each, and takes the value of a vote from the proposal the vote is for, so a node cannot lock one value and precommit another (the tests of the locks with several proposals are in `consensus/zbft/core/lottery_test.go`).

## Committee odds (a model: reproduced by the tests of `consensus/zbft/draw`)

A committee of `n` members is bad when at least `ceil(n/3)` are adversarial. With each member adversarial with probability p, independent, and 30 minute epochs (17,520 a year):

- p = 20%: n = 100: 12.9 a year; n = 200: once in 10.7 years; n = 400: once in about 321,000 years.
- p = 25%: n = 100: 483 a year; n = 200: 76.5 a year; n = 400: 1.5 a year; n = 600: once in 19 years.
- A rule which lets a coalition of 20% of the seats reach 25% of the committee (a rotation which needs 80% of the seats) is read in the 25% row.
- A bad committee is a stall for certain, and a break of safety only if the adversary also controls the network. Offline honest members count against liveness and are not in these numbers.

## What the tests show

- Unit: `consensus/zbft/staking` (staking, term keys, seeds, slashing, evidence, beacon: mutation checked), `consensus/zbft/draw`, `consensus/zbft/core` (lottery, detector, the copy of the Tendermint tests), `core/types` (header with a reveal: encoding, JSON, copy, hash; the goldens of the other headers unchanged), `params` (the checks of the config), `core` (genesis, committee draw and exclusion, recovery lookup).
- Real processes (`consensus/e2e`, `TEST_MODE=blackbox`): `TestZBFTNetwork`, `TestZBFTLivenessAndSafety` (one node down: the chain goes on; two: it stops), `TestZBFTStaking`, `TestZBFTEngineTransport` (and through relays), `TestZBFTTermKeys`, `TestZBFTTermRotation`, `TestZBFTLottery`, `TestZBFTEquivocationEvidence`, `TestZBFTBeacon`, `TestZBFTRecovery`.

## Not verified, and limits

- That Tendermint's accountability rules hold with a lottery of proposers and a drawn committee: the safety of the votes does not depend on who proposes (votes count by block hash), but this was argued and tested, not proved.
- The seed has the bias above and was not reviewed by a cryptographer. The odds of a bad committee are a model (binomial, independent members), not a measurement.
- Behaviour on a wide area network, with large blocks, packet loss or a power loss was not tested (only on one host).
- A node of the committee which restarts takes its locks back from a log (`WAL`); a restart in the middle of the signing of a vote was tested through the unit tests of the log only.
- The window of the lottery is a fixed time, not adaptive; a node locked on another value waits for the timeout instead of prevoting nil at once (slower, safe).
- The detector does not send evidence; the committee exclusion keeps guilty keys when it would leave an invalid committee (a four member chain cannot exclude).
- A recovery needs the operators to agree out of band; it is a hard fork, and a recovery which leaves two or three stakers halts again.
- A staker can unbond and claim during a term and keep its term keys: its keys stay in the committee, and the fines of the beacon and of evidence are taken from the stake which is left (bonded and queued). Nothing ties the unbonding period to the length of a term; evidence is also limited to the unbonding period. Choose an unbonding period at least as long as a term plus its freeze.
- The count of misses in a row is per key, and a key lives one term: "three in a row" does not cross a term.
- A reveal recorded before a recovery fork belongs to the index it had in the old committee; the epoch of the fork credits it to the member with that index of the new one (deterministic, so nodes agree, but wrong for the epoch of the fork).
- The router of a node which does not restart keeps the old committee for the fork epoch: restart every node at a fork.
- The state of the beacon is not pruned: a reveal is one slot (about one for each member of the committee for each epoch, 100 slots at the default size, a few million a year at 30 minute epochs). Zeroing the slots of old epochs after the seed is made would save the disk and lose `getBeacon` for those epochs; it is not done.
- `term-freeze` must be at least one epoch (the seed of the first epoch of a term is known one epoch before it begins); the default is two. An epoch should have at least three blocks for each member of the committee, or the windows of the reveals are too short for a reveal to arrive in time (the config does not check it: the size of the committee is not known at the genesis).
- The recovery committee is decoded from its BLS keys each time the header chain asks for the epoch of a fork height (a few milliseconds a key, for the headers of the one epoch of the fork).
- Staking is public only. The anonymous stage B of the issue (seats as private notes) is not built.
