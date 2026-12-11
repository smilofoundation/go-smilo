# Verifiable lottery as a Sport speaker policy

**TLDR:** with `"policy": 1` in the genesis file, each block's speaker is drawn at random in a way every node can check. Round robin stays the default. This is not Dusk's blind bid. Design, limits and next steps are in `docs/sport-lottery.md`.

## The old branch

Each node drew the speaker with its own private key, so the nodes disagreed, the proof was never sent, and the lottery became the default. The branch was merged with `master`'s tree, so its history is kept and none of its code is applied.

## Added

- Each block carries its proposer's VRF proof over the previous block's randomness. Headers without a correct proof are invalid.
- The speaker of each round is drawn from that randomness.
- A proposal must be built by a speaker of its height.
- A port of `vechain/go-ecvrf` (MIT) with its test vectors.
- SportDAO refuses a proof.
- An end to end test with four real nodes, which checks every block against the draw.

## Limits

Not secret, not weighted by stake, a speaker can stay silent to avoid a seed, Sport only, VRF draft 06 rather than RFC 9381, no outside security review.
