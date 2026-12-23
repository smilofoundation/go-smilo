# Sport lottery speaker selection

**TLDR:** Sport can draw each block's speaker at random, in a way every node can check. It is off by default. This is not Dusk's blind bid: who wins is public, and every validator has the same chance.

## Switch it on

Set the speaker policy in the genesis file of a new chain:

```
"sport": { "epoch": 30000, "policy": 1 }
```

- `0` (default) is round robin, `1` is the lottery.
- Every node takes the policy from the genesis block. There is no command line flag.
- Switching an existing chain over is not supported. A chain whose genesis block already said `"policy": 1` ran round robin before the lottery existed, and the engine now refuses to start on it.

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
- A proposal must be built by a speaker of its round or of an earlier one, so that a locked block can be proposed again. No proof of the lock is asked for.
- Voting is the unchanged Sport protocol.
- The VRF is ECVRF-SECP256K1-SHA256-TAI on the node keys, ported from `vechain/go-ecvrf` and checked against its test vectors.

## What it gives, and what it does not

- Nobody can change a seed by changing what is in a block: it depends only on the proposer's key, the previous seed and the block number.
- **Not secret:** once block `n-1` is committed, everybody knows who speaks at `n`. The speaker can be targeted, as with round robin.
- **Some bias is possible:**
  - A speaker who dislikes its seed can stay silent. It loses its block, and the next round's speaker decides.
  - The speaker of a later round can propose its own block, or the block of an earlier round even if nobody locked it, and so pick among their seeds.
  - The draw is taken modulo the number of validators. The proposer of block `n-1`, who knows its seed, can pick which set that is when its own vote decides whether a validator joins or leaves.
- **Not weighted:** stake plays no part.
- **Sport only:** SportDAO ignores the policy.
- The VRF follows draft 06 of the IETF specification, not the final RFC 9381.
- The nonce of a proof has a domain tag (RFC 6979 section 3.6, `nonceTag`), from `v1.17.11.2`. Without it the nonce was the one deterministic ECDSA takes for the digest `SHA256(compressed point the input hashes to)`, and one proof plus one ECDSA signature of that digest with the validator key would give the key away. No path in the node signs such a digest: the wallet and RPC paths sign `Keccak256(data)` or the `TextHash` of a text, the engines sign `Keccak256` of their messages, and rlpx signs with an ephemeral key. Only the Go function `keystore.SignHash` takes a raw digest. Its callers in the node sign transaction hashes (`accounts/abi/bind`), and the `mobile` library passes on the hash which an app gives it (the app is the signer's caller there, not an RPC of the node); no RPC, `ethkey` or signer API call signs a digest of the caller's choosing (checked on 2026-12-23 by listing the callers of `SignHash`, `SignHashWithPassphrase` and `crypto.Sign`). The tag closes the gap for a future caller. Outputs are unchanged and proofs made before the tag still verify; the proofs themselves differ. Issue #237.
- Neither the port nor this design has had an outside security review.

## Where this stands against the original idea

**TLDR:** build the lottery in steps, as a speaker policy of Sport. A separate consensus engine would repeat voting code which is already tested.

The goal of the `lottery` branch was a Dusk-like lottery with proof of blind bid. That branch did not work: each node drew with its own private key, so nodes disagreed about the speaker, and the proof was never sent or checked. It also made the lottery the default. Its code was dropped.

- **Step 1, done here:** public, verifiable draw.
- **Step 2, secret leader election:** each validator privately computes a VRF ticket, and proposes with the proof if it is low enough. Nobody knows the speaker before it speaks. It needs rules for zero or several winners, and a change to how Sport accepts proposals. Stake weighting fits here.
- **Step 3, blind bid:** hide the stake as well. It needs a bid contract, zero knowledge proofs and their circuits, and an audit by cryptographers.

Recommendation: take step 2 if targeting the speaker is a real threat to you. Take step 3 only if hiding stake is a hard requirement. Dusk's [current documentation](https://docs.dusk.network/learn/core-components/) describes public, stake-weighted sortition (Succinct Attestation) without blind bids, which are described in its [older whitepaper](https://dusk.network/uploads/The_Dusk_Network_Whitepaper_v3_0_0.pdf).

## Tests

- `consensus/sport/vrf`: the original test vectors (outputs equal, old proofs verify, new proofs differ), a pinned proof, the nonce against the ECDSA nonce of the digest it used to meet, and proofs which must be refused.
- `consensus/sport/backend`: headers with missing or wrong proofs, and two nodes drawing the same speakers.
- `consensus/sport/fullnode`, `smilobftcore`: fairness of the draw, and the author rule.
- `consensus/e2e` (`make test-e2e`): four real nodes with the lottery, public and private transactions, and every block checked against the draw.
