# Sport lottery speaker selection

**TLDR:** Sport can draw each block's speaker at random, in a way every node can check. It is off by default. This is not Dusk's blind bid: who wins is public, and every validator has the same chance.

## Switch it on

Set the speaker policy in the genesis file of a new chain:

```
"sport": { "epoch": 30000, "policy": 1 }
```

- `0` (default) is round robin, `1` is the lottery.
- Every node takes the policy from the genesis block. There is no command line flag.
- Switching an existing chain over is not supported.

## How it works

**TLDR:** each block carries its proposer's proof of a random number, which decides who speaks next.

```
seed(0)    = hash of the genesis block
proof(n)   = VRF_prove(proposer key, "smilo-sport-lottery" | seed(n-1) | n)
seed(n)    = VRF output of proof(n)
speaker    = validators[ keccak256(seed(n-1) | round) mod count ]
```

- A VRF (verifiable random function) output is fixed by the key and the input. Anybody can check it against the proposer's public key, which is recovered from the block seal.
- The proof is a fourth element of the Sport extra data. Round robin blocks are encoded as before, and refuse a proof.
- A header is invalid without a correct proof, so syncing nodes check it too.
- A proposal must be built by the speaker of its round, or of an earlier round when a locked block is proposed again.
- Voting is the unchanged Sport protocol.
- The VRF is ECVRF-SECP256K1-SHA256-TAI on the node keys, ported from `vechain/go-ecvrf` and checked against its test vectors.

## What it gives, and what it does not

- Nobody can choose the next seed by changing what is in a block.
- **Not secret:** once block `n-1` is committed, everybody knows who speaks at `n`. The speaker can be targeted, as with round robin.
- **Some bias is possible:** a speaker who dislikes its seed can stay silent. It loses its block, and the next round's speaker decides.
- **Not weighted:** stake plays no part.
- **Sport only:** SportDAO ignores the policy.
- The VRF follows draft 06 of the IETF specification, not the final RFC 9381.
- Neither the port nor this design has had an outside security review.

## Where this stands against the original idea

**TLDR:** build the lottery in steps, as a speaker policy of Sport. A separate consensus engine would repeat voting code which is already tested.

The goal of the `lottery` branch was a Dusk-like lottery with proof of blind bid. That branch did not work: each node drew with its own private key, so nodes disagreed about the speaker, and the proof was never sent or checked. It also made the lottery the default. Its code was dropped.

- **Step 1, done here:** public, verifiable draw.
- **Step 2, secret leader election:** each validator privately computes a VRF ticket, and proposes with the proof if it is low enough. Nobody knows the speaker before it speaks. It needs rules for zero or several winners, and a change to how Sport accepts proposals. Stake weighting fits here.
- **Step 3, blind bid:** hide the stake as well. It needs a bid contract, zero knowledge proofs and their circuits, and an audit by cryptographers.

Recommendation: take step 2 if targeting the speaker is a real threat to you. Take step 3 only if hiding stake is a hard requirement. Dusk's [current documentation](https://docs.dusk.network/learn/core-components/) describes public, stake-weighted sortition (Succinct Attestation) without blind bids, which are described in its [older whitepaper](https://dusk.network/uploads/The_Dusk_Network_Whitepaper_v3_0_0.pdf).

## Tests

- `consensus/sport/vrf`: the original test vectors, and proofs which must be refused.
- `consensus/sport/backend`: headers with missing or wrong proofs, and two nodes drawing the same speakers.
- `consensus/sport/fullnode`, `smilobftcore`: fairness of the draw, and the author rule.
- `consensus/e2e` (`make test-e2e`): four real nodes with the lottery, public and private transactions, and every block checked against the draw.
