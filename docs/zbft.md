# ZBFT (draft, not usable)

**TLDR:** ZBFT is the planned consensus engine of issue #252: the Tendermint algorithm with native staking, term keys, a random committee, a secret proposer and verdicts for keys. **Nothing of the engine exists yet and the `zbft` genesis key does not exist.** What is in the node today is one pure package, `consensus/zbft/draw`: the committee draw, the seed function (version 1, a proposal) and the exact odds of a bad committee. This page says what the package does and, as the issue asks, what must hold for the engine to be safe, and what is not verified.

## `consensus/zbft/draw`

- `Committee(seed, keys, m)` draws `m` distinct keys from the keys of a term, each with the same chance (one seat, one vote). The keys are sorted (ascending bytes) first, so the order in which they registered does not matter; the committee comes back in that order and a member's index is its place in it. Integer arithmetic only: a stream of `keccak256("zbft/draw/1", seed, counter)`, a uniform integer below a bound with no modulo bias (the threshold method), a partial Fisher-Yates shuffle. A key twice or an empty key is refused. If `m` is not below the number of keys, all of them are the committee. The committee holds copies of the keys. Cost (measured by the code review): 1,000,000 keys and 500 members take about 0.6 s and 32 MB, almost all of it the sort: a node should keep the keys of a term sorted. Once per epoch that is acceptable.
- `DeriveSeed(chainID, epoch, previousSeed, window)` is the seed of an epoch from the contributions of the blocks of a window, in block order. A block with no contribution (nil or empty: the same thing) is part of the hash (a missing winner changes the seed: it is not skipped). The encoding is injective: fixed tag, chain, epoch, previous seed, count, then for each block its place, a marker and, if there is one, the length and the bytes. **Version 1 is a proposal.** Which blocks feed it, how many, what a withheld block gives to an attacker: see "Seed" below. Do not build on the exact input before that is settled.
- `BadCommitteeBinomial`, `BadCommitteeHypergeometric`, `PerYear`: the probability that at least a third of a committee is adversarial (with and without replacement), exact sums turned into a float at the end (a probability below about 5e-324 comes out as 0: "below that", not "impossible"); `n` is at most `MaxOddsN` (5000), else NaN. Tools for choosing the size of the committee and for the tests, not part of the consensus.
- Tests: determinism, the order of the keys, edges, a gross-bias check of single keys and pairs (60,000 draws, 5 standard deviations: it sees a bias of a few percent, not less; the proof that the draw is uniform is the algorithm, a partial Fisher-Yates over an unbiased integer), no modulo bias (also for a bound of 3 x 2^62, where it is large), fixtures, the words of the stream at the counters 0, 255, 256 and 65536, a committee of 1,200 members, the seed function and its framing, the odds of the issue and exact values. The fixtures are also the output of `consensus/zbft/draw/testdata/crosscheck.py`, plain Python with its own Keccak-256 and sampling. **It is a transliteration of the same algorithm**: it catches errors of the Go code (and of its Keccak use), not errors of the design.

## What must hold for the engine (from the plan review of 2026-12-12)

Agreement of Tendermint (never two committed values at one height) does not depend on who proposes: votes are counted per block hash. It needs:

- **H1** the committee of a height is a deterministic function of the finalized chain before its epoch starts: the seed, the registrations, the draw, the canonical order. Every honest node must compute the same one.
- **H2** the adversarial voting power in that committee is at most F (a third, rounded down as `bft.F`), and the quorum is `ceil(2P/3)`.
- **H3** a correct node prevotes at most once and precommits at most once in a round.
- **H4** the locking rules: precommit a value only after a quorum of prevotes for it; prevote another value than the locked one only if the lock round is not above the valid round and a quorum of prevotes backs the valid round.

What the code does today and a secret proposer with several winners in a round changes (Tendermint copy, not yet written): the round messages hold one proposal per round (`message/round_messages.go`), the quorum checks run only for that proposal, and `SendPrevote`/`SendPrecommit` take the value from it. If a quorum check were made to run for another proposal B while `SendPrecommit` still read the stored proposal A, a node could lock B and precommit A, which breaks H4. The accountability rules (PN, PO, PVN, PVO) and `isProposerValid` assume one known proposer per round.

## Committee odds (reproduced by the tests)

A committee of `n` members is bad when at least `ceil(n/3)` are adversarial. With the binomial model of the issue (each member adversarial with probability p, independent), 30 minute epochs (17,520 a year):

- p = 20%: n = 100: 12.9 a year; n = 200: once in 10.7 years; n = 400: once in about 321,000 years.
- p = 25%: n = 100: 483 a year; n = 200: 76.5 a year; n = 400: 1.5 a year; n = 600: once in 19 years.
- Without replacement, 25%, n = 200: 70 a year with 10,000 seats, 49 with 2,000, 28 with 1,000.
- **The issue's rule that a rotation needs 80% of the seats lets a coalition of 20% reach 25% of the committee**, so the 25% row is the one to read for it.
- A bad committee is a stall for certain, and a break of safety only if the adversary also controls the network. Offline honest members count against liveness and are not in these numbers.

## Seed

- A VRF output cannot be ground for a fixed key and input, but a winner can withhold its block: the cost is one failed round and the lost reward, and it is not punishable when the winner is secret (a silent winner looks like a non-winner).
- The plan review's model (not a proof): if only the last adversarial blocks before the seed is fixed are informed, the chance of an attacker to get a bad committee grows by `(1-p)/(1-2p)` (1.33 at p = 0.2, 1.5 at 0.25, 1.97 at 0.33; n = 200, p = 0.2: once in 10.7 years becomes once in 8.0). If the seed hashes many blocks and the adversary controls many of them, each of its blocks is a bit: 17 bits take n = 200, p = 0.2 from 5e-6 to about 1/2 per epoch. Tendermint adds choices Algorand does not have (several winners per round, several rounds per height, a winner can send its proposal to only part of the nodes).
- Open: which outputs feed the seed, how many blocks, what a missing winner contributes, whether a delayed or threshold source is needed. This needs a cryptographic review.

## Not verified

- That Tendermint's accountability holds with a sampled committee and a secret proposer; the soundness of stage B; the seed bias beyond the model; that the engine runs at all (nothing of it is written).
